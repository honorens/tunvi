#import "PacketTunnelProvider.h"
#import "../cmd/tunvi-app/TunnelCredential.h"
#import "TunviPacket.h"
#import "../cmd/tunvi-app/TunviVPN.h"
#if TARGET_OS_OSX
#import "../cmd/tunvi-app/CredentialIPC.h"
#endif

@import Network;
#include <arpa/inet.h>
#include <dns_sd.h>
#include <ifaddrs.h>
#include <net/if.h>
#include <netinet/in.h>
#include <sys/socket.h>

// A process hosts a single active Packet Tunnel. The engine joins its I/O
// workers in Stop, before another engine can acquire this port.
static NSLock *PortLock(void) {
    static NSLock *lock;
    static dispatch_once_t once;
    dispatch_once(&once, ^{ lock = [NSLock new]; });
    return lock;
}

static NEPacketTunnelFlow *OutputFlow;
static uint32_t PhysicalIndex;
static uint32_t VirtualIndex;
static NSString *const TunnelIPv4 = @"198.18.0.1";
static NSString *const TunnelDNS = @"1.1.1.1";
static const NSInteger MTU = 1500;
static const NSTimeInterval StartupLimit = 35;
static const int64_t RetryNanos = 5 * NSEC_PER_SEC;

static BOOL ClaimPort(NEPacketTunnelFlow *flow, uint32_t index, uint32_t virtual) {
    NSLock *lock = PortLock();
    [lock lock];
    BOOL claimed = flow != nil && OutputFlow == nil;
    if (claimed) {
        OutputFlow = flow;
        PhysicalIndex = index;
        VirtualIndex = virtual;
    }
    [lock unlock];
    return claimed;
}

static void SetPhysicalIndex(NEPacketTunnelFlow *flow, uint32_t index) {
    NSLock *lock = PortLock();
    [lock lock];
    if (OutputFlow == flow) {
        PhysicalIndex = index == VirtualIndex ? 0 : index;
    }
    [lock unlock];
}

static void ReleasePort(NEPacketTunnelFlow *flow) {
    NSLock *lock = PortLock();
    [lock lock];
    if (OutputFlow == flow) {
        OutputFlow = nil;
        PhysicalIndex = 0;
        VirtualIndex = 0;
    }
    [lock unlock];
}

static int32_t BindIPv4(int32_t fd, BOOL throughTunnel) {
    NSLock *lock = PortLock();
    [lock lock];
    uint32_t index = PhysicalIndex == 0 ? 0 : (throughTunnel ? VirtualIndex : PhysicalIndex);
    BOOL ok = index != 0 && setsockopt(fd, IPPROTO_IP, IP_BOUND_IF, &index, sizeof(index)) == 0;
    [lock unlock];
    return ok;
}

int32_t TunviPacketProtect(int32_t fd) {
    return BindIPv4(fd, NO);
}

int32_t TunviPacketBindProbe(int32_t fd) {
    return BindIPv4(fd, YES);
}

int32_t TunviPacketOutput(void *packet, int32_t len) {
    @autoreleasepool {
        if (packet == NULL || len <= 0 || len > UINT16_MAX) {
            return 0;
        }
        uint8_t version = ((const uint8_t *)packet)[0] >> 4;
        if (version != 4 && version != 6) {
            return 0;
        }
        NSData *data = [NSData dataWithBytes:packet length:(NSUInteger)len];
        NSLock *lock = PortLock();
        [lock lock];
        BOOL ok = PhysicalIndex != 0 &&
                  [OutputFlow writePackets:@[data] withProtocols:@[@(version == 4 ? AF_INET : AF_INET6)]];
        [lock unlock];
        return ok;
    }
}

static NSError *TunnelError(TunviVPNCode code) {
    // Never pass platform, engine, or profile error strings to the OS.
    return [NSError errorWithDomain:TunviTunnelErrorDomain code:code userInfo:nil];
}

static NSTimeInterval Now(void) {
    return TunviMonotonicTime();
}

static NEPacketTunnelNetworkSettings *FullTunnelSettings(void) {
    // This value is a virtual peer, not the user's server or its credential.
    NEPacketTunnelNetworkSettings *settings =
        [[NEPacketTunnelNetworkSettings alloc] initWithTunnelRemoteAddress:@"198.18.0.2"];
    settings.MTU = @(MTU);
    NEIPv4Settings *ipv4 = [[NEIPv4Settings alloc] initWithAddresses:@[TunnelIPv4]
                                                       subnetMasks:@[@"255.255.255.255"]];
    ipv4.includedRoutes = @[[NEIPv4Route defaultRoute]];
    settings.IPv4Settings = ipv4;
    NEIPv6Settings *ipv6 = [[NEIPv6Settings alloc] initWithAddresses:@[@"fd00:7475:6e76:6900::1"]
                                               networkPrefixLengths:@[@64]];
    // The IPv4-only engine drops IPv6 instead of allowing it out unprotected.
    ipv6.includedRoutes = @[[NEIPv6Route defaultRoute]];
    settings.IPv6Settings = ipv6;
    NEDNSSettings *dns = [[NEDNSSettings alloc] initWithServers:@[TunnelDNS]];
    dns.matchDomains = @[@""];
    settings.DNSSettings = dns;
    return settings;
}

static uint32_t TunnelIndex(NEPacketTunnelProvider *provider) {
    if (@available(iOS 18.0, macOS 15.0, *)) {
        nw_interface_t interface = provider.virtualInterface;
        if (interface != nil) {
            return nw_interface_get_index(interface);
        }
    }
    // Older versions do not expose virtualInterface. Identify the installed
    // point-to-point interface by its configured address, not a private FD.
    struct in_addr expected;
    if (inet_pton(AF_INET, TunnelIPv4.UTF8String, &expected) != 1) {
        return 0;
    }
    struct ifaddrs *interfaces;
    if (getifaddrs(&interfaces) != 0) {
        return 0;
    }
    uint32_t index = 0;
    for (struct ifaddrs *it = interfaces; it != NULL; it = it->ifa_next) {
        if (it->ifa_addr == NULL || it->ifa_addr->sa_family != AF_INET ||
            (it->ifa_flags & (IFF_UP | IFF_POINTOPOINT)) != (IFF_UP | IFF_POINTOPOINT)) {
            continue;
        }
        const struct sockaddr_in *address = (const struct sockaddr_in *)it->ifa_addr;
        if (address->sin_addr.s_addr != expected.s_addr) {
            continue;
        }
        uint32_t candidate = if_nametoindex(it->ifa_name);
        if (index != 0 && candidate != index) {
            index = 0;
            break;
        }
        index = candidate;
    }
    freeifaddrs(interfaces);
    return index;
}

static uint32_t UplinkIndex(nw_path_t path) {
    if (nw_path_get_status(path) != nw_path_status_satisfied || !nw_path_has_ipv4(path)) {
        return 0;
    }
    __block uint32_t index = 0;
    nw_path_enumerate_interfaces(path, ^bool(nw_interface_t interface) {
        nw_interface_type_t type = nw_interface_get_type(interface);
        if ((type == nw_interface_type_wifi || type == nw_interface_type_cellular ||
             type == nw_interface_type_wired) && nw_path_uses_interface_type(path, type)) {
            index = nw_interface_get_index(interface);
        }
        return index == 0;
    });
    return index;
}

static NSString *BootstrapHost(NSData *link) {
    // The app passes a profile already validated by Go. Give the resolver
    // only the hostname, never the URL, userinfo, parameters, or fragment.
    NSString *raw = [[NSString alloc] initWithData:link encoding:NSUTF8StringEncoding];
    NSURLComponents *url = [NSURLComponents componentsWithString:raw ?: @""];
    NSString *host = url.host;
    if (![url.scheme isEqualToString:@"vless"] || url.port.intValue != 443 ||
        host.length == 0 || host.length > 253 || ![host containsString:@"."] ||
        [host hasSuffix:@"."] || [host hasPrefix:@"."]) {
        return nil;
    }
    NSCharacterSet *invalid = [[NSCharacterSet characterSetWithCharactersInString:
                               @"abcdefghijklmnopqrstuvwxyz0123456789.-"] invertedSet];
    return [host rangeOfCharacterFromSet:invalid].location == NSNotFound ?
        [host stringByAppendingString:@"."] : nil;
}

static BOOL UsableEndpoint(uint32_t address) {
    address = ntohl(address);
    return address != 0 && address != UINT32_MAX &&
        (address >> 24) != 127 && (address >> 16) != 0xa9fe &&
        (address >> 28) != 0xe;
}

typedef void (^StartReply)(NSError *);
typedef void (^StopReply)(void);

@interface TunviProviderRun : NSObject
@property(nonatomic, copy) NSString *attempt;
@property(nonatomic, strong) NSData *link;
@property(nonatomic, copy) StartReply startReply;
@property(nonatomic, strong) NSMutableArray<StopReply> *stopReplies;
@property(nonatomic, strong) dispatch_source_t timer;
@property(nonatomic, strong) nw_path_monitor_t monitor;
@property(nonatomic, strong) nw_path_t path;
@property(nonatomic) DNSServiceRef resolver;
@property(nonatomic, strong) PacketTunnelProvider *resolverOwner;
@property(nonatomic, copy) NSString *host;
@property(nonatomic, copy) NSString *endpoint;
@property(nonatomic) uint32_t uplink;
@property(nonatomic) NSUInteger generation;
@property(nonatomic) NSTimeInterval deadline;
@property(nonatomic) BOOL settingsReady;
@property(nonatomic) BOOL portClaimed;
@property(nonatomic) BOOL engineRequested;
@property(nonatomic) BOOL engineReady;
@property(nonatomic) BOOL reading;
@property(nonatomic) BOOL stopping;
@property(nonatomic) BOOL healthy;
@property(nonatomic) BOOL killSwitch;
@property(nonatomic) BOOL autostart; // the credential stays for the next start by iOS
@end

@implementation TunviProviderRun
@end

@interface PacketTunnelProvider ()
@property(nonatomic, strong) dispatch_queue_t queue;
@property(nonatomic, strong) dispatch_queue_t engineQueue;
@property(nonatomic, strong) TunviProviderRun *run;
- (void)resolved:(DNSServiceRef)resolver flags:(DNSServiceFlags)flags
        interface:(uint32_t)interface error:(DNSServiceErrorType)error
          address:(const struct sockaddr *)address;
@end

static void DNSSD_API Resolved(DNSServiceRef resolver, DNSServiceFlags flags, uint32_t interface,
                              DNSServiceErrorType error, const char *hostname, const struct sockaddr *address,
                              uint32_t ttl, void *context) {
    PacketTunnelProvider *provider = (__bridge PacketTunnelProvider *)context;
    [provider resolved:resolver flags:flags interface:interface error:error address:address];
}

@implementation PacketTunnelProvider

- (instancetype)init {
    self = [super init];
    if (self) {
        _queue = dispatch_queue_create("io.github.honorens.tunvi.packet.state", DISPATCH_QUEUE_SERIAL);
        _engineQueue = dispatch_queue_create("io.github.honorens.tunvi.packet.engine", DISPATCH_QUEUE_SERIAL);
    }
    return self;
}

- (void)cancelDNS:(TunviProviderRun *)run {
    if (run.resolver != NULL) {
        // DNSServiceSetDispatchQueue requires deallocation on the same queue.
        DNSServiceRefDeallocate(run.resolver);
        run.resolver = NULL;
        run.resolverOwner = nil;
    }
}

- (void)teardown:(TunviProviderRun *)run code:(TunviVPNCode)code {
    if (run.stopping) {
        return;
    }
    run.stopping = YES;
    run.generation++;
    run.link = nil;
    run.engineReady = NO;
    run.healthy = NO;
    self.reasserting = NO;
    [self cancelDNS:run];
    dispatch_source_cancel(run.timer);
    nw_path_monitor_cancel(run.monitor);
#if TARGET_OS_IOS
    if (!run.autostart) TunviDeleteCredential(run.attempt);
#endif
    if (run.portClaimed) {
        SetPhysicalIndex(self.packetFlow, 0);
    }
    dispatch_async(self.engineQueue, ^{
        if (run.portClaimed) {
            TunviPacketStop();
            ReleasePort(self.packetFlow);
        }
        dispatch_async(self.queue, ^{
            self.run = nil;
            StartReply startReply = run.startReply;
            run.startReply = nil;
            if (startReply != nil) {
                startReply(TunnelError(code == TunviVPNOK ? TunviVPNConnectFailed : code));
            } else if (code != TunviVPNOK && run.stopReplies.count == 0) {
                [self cancelTunnelWithError:TunnelError(code)];
            }
            for (StopReply stopReply in run.stopReplies) {
                stopReply();
            }
        });
    });
}

// Ends the tunnel, or keeps it with the kill switch once it has worked: with
// includeAllNetworks nothing leaves the device while the engine starts again.
- (void)failed:(TunviProviderRun *)run code:(TunviVPNCode)code {
    if (!run.killSwitch || run.startReply != nil) {
        [self teardown:run code:code];
        return;
    }
    run.generation++;
    run.engineReady = NO;
    run.engineRequested = NO;
    run.healthy = NO;
    run.deadline = Now() + StartupLimit;
    self.reasserting = YES;
    NSUInteger generation = run.generation;
    dispatch_async(self.engineQueue, ^{ TunviPacketStop(); });
    dispatch_after(dispatch_time(DISPATCH_TIME_NOW, RetryNanos), self.queue, ^{
        if (!run.stopping && run.generation == generation) [self startEngine:run];
    });
}

- (void)readPackets:(TunviProviderRun *)run {
    if (run.reading || !run.engineReady || run.stopping) {
        return;
    }
    run.reading = YES;
    __weak PacketTunnelProvider *weakSelf = self;
    __weak TunviProviderRun *weakRun = run;
    [self.packetFlow readPacketsWithCompletionHandler:^(NSArray<NSData *> *packets, NSArray<NSNumber *> *protocols) {
        PacketTunnelProvider *provider = weakSelf;
        TunviProviderRun *current = weakRun;
        if (provider == nil || current == nil) {
            return;
        }
        dispatch_async(provider.queue, ^{
            if (provider.run != current || current.stopping) {
                return;
            }
            current.reading = NO;
            if (current.engineReady) {
                NSUInteger count = MIN(packets.count, protocols.count);
                for (NSUInteger i = 0; i < count; i++) {
                    if (protocols[i].intValue != AF_INET) {
                        continue; // Captured IPv6 is blocked, not forwarded or bypassed.
                    }
                    NSData *packet = packets[i];
                    if (packet.length > 0 && packet.length <= UINT16_MAX) {
                        TunviPacketInput((void *)packet.bytes, (int32_t)packet.length);
                    }
                }
            }
            [provider readPackets:current];
        });
    }];
}

- (void)startEngine:(TunviProviderRun *)run {
    if (!run.settingsReady || run.uplink == 0 || run.engineRequested || run.stopping) {
        return;
    }
    if (!run.portClaimed) {
        uint32_t virtual = TunnelIndex(self);
        if (virtual == 0 || virtual == run.uplink) {
            [self teardown:run code:TunviVPNConnectFailed];
            return;
        }
        run.portClaimed = ClaimPort(self.packetFlow, run.uplink, virtual);
        if (!run.portClaimed) {
            [self teardown:run code:TunviVPNBusy];
            return;
        }
    }
    NSUInteger generation = run.generation;
    NSData *link = run.link;
    NSString *endpoint = run.endpoint;
    run.engineRequested = YES;
    dispatch_async(self.engineQueue, ^{
        __block BOOL current;
        dispatch_sync(self.queue, ^{
            current = !run.stopping && run.generation == generation;
        });
        if (!current) {
            return;
        }
        NSMutableData *cstring = [link mutableCopy];
        const char nul = '\0';
        [cstring appendBytes:&nul length:1];
        char address[INET_ADDRSTRLEN];
        char dns[INET_ADDRSTRLEN];
        BOOL copied = [endpoint getCString:address maxLength:sizeof(address) encoding:NSASCIIStringEncoding] &&
                      [TunnelDNS getCString:dns maxLength:sizeof(dns) encoding:NSASCIIStringEncoding];
        int32_t result = copied ? TunviPacketStart(cstring.mutableBytes, address, dns, 0) : 0;
        memset_s(cstring.mutableBytes, cstring.length, 0, cstring.length);
        dispatch_async(self.queue, ^{
            if (run.stopping || run.generation != generation) {
                return;
            }
            if (result != 1) {
                [self failed:run code:TunviVPNConnectFailed];
                return;
            }
            run.engineReady = YES;
            [self readPackets:run];
        });
    });
}

- (void)resolved:(DNSServiceRef)resolver flags:(DNSServiceFlags)flags
        interface:(uint32_t)interface error:(DNSServiceErrorType)error
          address:(const struct sockaddr *)address {
    TunviProviderRun *run = self.run;
    if (run == nil || run.stopping || run.resolver != resolver) {
        return;
    }
    if (error != kDNSServiceErr_NoError) {
        [self teardown:run code:TunviVPNConnectFailed];
        return;
    }
    char endpoint[INET_ADDRSTRLEN];
    const struct sockaddr_in *ipv4 = (const struct sockaddr_in *)address;
    BOOL valid = (flags & kDNSServiceFlagsAdd) != 0 && (interface == 0 || interface == run.uplink) &&
        address != NULL && address->sa_family == AF_INET && address->sa_len >= sizeof(*ipv4) &&
        UsableEndpoint(ipv4->sin_addr.s_addr) &&
        inet_ntop(AF_INET, &ipv4->sin_addr, endpoint, sizeof(endpoint)) != NULL;
    if (!valid) {
        if ((flags & kDNSServiceFlagsMoreComing) == 0) {
            [self teardown:run code:TunviVPNConnectFailed];
        }
        return;
    }
    [self cancelDNS:run];
    run.endpoint = [NSString stringWithUTF8String:endpoint];
    run.host = nil;

    // Install the tunnel DNS only after bootstrap. Keep the endpoint pinned
    // across path changes; no physical DNS is sent after the tunnel starts.
    __weak PacketTunnelProvider *weakSelf = self;
    __weak TunviProviderRun *weakRun = run;
    [self setTunnelNetworkSettings:FullTunnelSettings() completionHandler:^(NSError *settingsError) {
        PacketTunnelProvider *provider = weakSelf;
        TunviProviderRun *current = weakRun;
        if (provider == nil || current == nil) {
            return;
        }
        dispatch_async(provider.queue, ^{
            if (provider.run != current || current.stopping) {
                return;
            }
            if (settingsError != nil) {
                [provider teardown:current code:TunviVPNConnectFailed];
            } else {
                current.settingsReady = YES;
                [provider startEngine:current];
            }
        });
    }];
}

- (void)bootstrap:(TunviProviderRun *)run {
    if (run.uplink == 0) {
        return;
    }
    DNSServiceRef resolver = NULL;
    // Scope the single bootstrap lookup to the physical interface's system
    // resolver. Never retry with a different/public resolver or interface 0.
    DNSServiceErrorType error = DNSServiceGetAddrInfo(&resolver, kDNSServiceFlagsTimeout, run.uplink,
        kDNSServiceProtocol_IPv4, run.host.UTF8String, Resolved, (__bridge void *)self);
    if (error != kDNSServiceErr_NoError) {
        [self teardown:run code:TunviVPNConnectFailed];
        return;
    }
    run.resolver = resolver;
    // DNS-SD borrows its context until canceled. The timeout and teardown
    // both cancel on the state queue, breaking this temporary ownership.
    run.resolverOwner = self;
    if (DNSServiceSetDispatchQueue(resolver, self.queue) != kDNSServiceErr_NoError) {
        [self teardown:run code:TunviVPNConnectFailed];
    }
}

- (void)pathChanged:(nw_path_t)path run:(TunviProviderRun *)run {
    if (run.stopping || (run.path != nil && nw_path_is_equal(run.path, path))) {
        return;
    }
    run.path = path;
    run.uplink = UplinkIndex(path);
    if (run.endpoint == nil) {
        [self cancelDNS:run];
        [self bootstrap:run];
        return;
    }
    if (run.engineRequested) {
        run.generation++;
        run.engineReady = NO;
        run.engineRequested = NO;
        run.healthy = NO;
        SetPhysicalIndex(self.packetFlow, 0);
        if (run.startReply == nil) {
            self.reasserting = YES;
            if (run.deadline == 0) {
                run.deadline = Now() + StartupLimit;
            }
        }
        dispatch_async(self.engineQueue, ^{ TunviPacketStop(); });
    }
    if (run.portClaimed) {
        uint32_t uplink = run.uplink;
        NSUInteger generation = run.generation;
        // Queue behind the old engine's Stop so its sockets cannot use the
        // replacement network, even if path notifications arrive rapidly.
        dispatch_async(self.engineQueue, ^{
            dispatch_sync(self.queue, ^{
                if (!run.stopping && run.generation == generation && run.uplink == uplink) {
                    SetPhysicalIndex(self.packetFlow, uplink);
                }
            });
        });
    }
    [self startEngine:run];
}

- (void)checkHealth:(TunviProviderRun *)run {
    if (run.stopping) {
        return;
    }
    if (run.deadline != 0 && Now() >= run.deadline) {
        [self failed:run code:run.engineReady ? TunviVPNProbeFailed : TunviVPNTimeout];
        return;
    }
    int32_t health = run.engineReady ? TunviPacketHealth() : 0;
    if (health < 0) {
        [self failed:run code:TunviVPNConnectFailed];
        return;
    }
    run.healthy = health == 1;
    if (run.healthy) {
        if (run.startReply != nil) {
            // A canceled handoff must not become an established tunnel.
#if TARGET_OS_OSX
            BOOL consumed = TunviCredentialIPCCommit(run.attempt);
#else
            BOOL consumed = run.autostart ? TunviReadCredential(run.attempt).length > 0
                                          : TunviConsumeCredential(run.attempt);
#endif
            if (!consumed) {
                [self teardown:run code:TunviVPNConnectFailed];
                return;
            }
            StartReply startReply = run.startReply;
            run.startReply = nil;
            startReply(nil);
        }
        run.deadline = 0;
        self.reasserting = NO;
    } else if (run.startReply == nil) {
        self.reasserting = YES;
        if (run.deadline == 0) {
            run.deadline = Now() + StartupLimit;
        }
    }
}

- (void)startTunnelWithOptions:(NSDictionary<NSString *, NSObject *> *)options
             completionHandler:(void (^)(NSError *))completionHandler {
    dispatch_async(self.queue, ^{
        if (self.run != nil) {
            completionHandler(TunnelError(TunviVPNBusy));
            return;
        }
        NEVPNProtocol *configuration = self.protocolConfiguration;
        if (![configuration isKindOfClass:NETunnelProviderProtocol.class] ||
            !configuration.includeAllNetworks || configuration.excludeLocalNetworks) {
            completionHandler(TunnelError(TunviVPNUnsupported));
            return;
        }
        if (@available(iOS 16.4, macOS 13.3, *)) {
            if (configuration.excludeAPNs || configuration.excludeCellularServices) {
                completionHandler(TunnelError(TunviVPNUnsupported));
                return;
            }
        }
        if (@available(iOS 17.4, macOS 14.4, *)) {
            if (configuration.excludeDeviceCommunication) {
                completionHandler(TunnelError(TunviVPNUnsupported));
                return;
            }
        }
        NSDictionary *provider = ((NETunnelProviderProtocol *)configuration).providerConfiguration;
        id attempt = options[TunviAttemptKey];
        id expiration = options[TunviDeadlineKey];
        BOOL autostart = NO;
#if TARGET_OS_IOS
        autostart = [provider[TunviAutostartKey] isEqual:@YES];
        if (attempt == nil && autostart) {
            // iOS starts the tunnel on demand, without the app and its options.
            attempt = provider[TunviAttemptKey];
            expiration = @(Now() + StartupLimit);
        }
#endif
        if (![TunviOwner isEqual:provider[TunviOwnerKey]] || !TunviValidAttempt(attempt) ||
            ![attempt isEqual:provider[TunviAttemptKey]] || ![expiration isKindOfClass:NSNumber.class]) {
            completionHandler(TunnelError(TunviVPNPermissionDenied));
            return;
        }
        NSTimeInterval remaining = [expiration doubleValue] - Now();
        if (!(remaining > 0 && remaining <= 50)) {
            completionHandler(TunnelError(TunviVPNTimeout));
            return;
        }
#if TARGET_OS_OSX
        NSData *link = TunviCredentialIPCTake(attempt);
#else
        NSData *link = TunviReadCredential(attempt);
#endif
        if (link.length == 0 || link.length > TunviVPNMaxProfileBytes || memchr(link.bytes, 0, link.length) != NULL) {
            completionHandler(TunnelError(TunviVPNInvalidProfile));
            return;
        }
        NSString *host = BootstrapHost(link);
        if (host == nil) {
            completionHandler(TunnelError(TunviVPNInvalidProfile));
            return;
        }
        TunviProviderRun *run = [TunviProviderRun new];
        run.attempt = attempt;
        run.link = link;
        run.host = host;
        run.startReply = completionHandler;
        run.killSwitch = [provider[TunviKillSwitchKey] isEqual:@YES];
        run.autostart = autostart;
        run.stopReplies = [NSMutableArray new];
        run.deadline = Now() + MIN(remaining, StartupLimit);
        self.run = run;

        __weak PacketTunnelProvider *weakSelf = self;
        __weak TunviProviderRun *weakRun = run;
        run.timer = dispatch_source_create(DISPATCH_SOURCE_TYPE_TIMER, 0, 0, self.queue);
        dispatch_source_set_timer(run.timer, dispatch_time(DISPATCH_TIME_NOW, 0),
                                  NSEC_PER_SEC / 2, NSEC_PER_SEC / 10);
        dispatch_source_set_event_handler(run.timer, ^{
            TunviProviderRun *current = weakRun;
            if (current != nil) {
                [weakSelf checkHealth:current];
            }
        });
        dispatch_activate(run.timer);
        run.monitor = nw_path_monitor_create();
        nw_path_monitor_set_queue(run.monitor, self.queue);
        nw_path_monitor_set_update_handler(run.monitor, ^(nw_path_t path) {
            TunviProviderRun *current = weakRun;
            if (current != nil) {
                [weakSelf pathChanged:path run:current];
            }
        });
        nw_path_monitor_start(run.monitor);
    });
}

- (void)stopTunnelWithReason:(NEProviderStopReason)reason completionHandler:(void (^)(void))completionHandler {
    dispatch_async(self.queue, ^{
        TunviProviderRun *run = self.run;
        if (run == nil) {
            completionHandler();
            return;
        }
        [run.stopReplies addObject:[completionHandler copy]];
        [self teardown:run code:TunviVPNOK];
    });
}

- (void)handleAppMessage:(NSData *)message completionHandler:(void (^)(NSData *))completionHandler {
    if (completionHandler == nil) {
        return;
    }
    dispatch_async(self.queue, ^{
        TunviProviderRun *run = self.run;
        NSData *healthMessage = run == nil ? nil :
            [[TunviHealthMessage stringByAppendingString:run.attempt] dataUsingEncoding:NSUTF8StringEncoding];
        if (healthMessage == nil || ![message isEqualToData:healthMessage]) {
            completionHandler(nil);
            return;
        }
        uint8_t value = !run.stopping && run.startReply == nil && run.engineReady && run.healthy &&
                        TunviPacketHealth() == 1;
        completionHandler([NSData dataWithBytes:&value length:1]);
    });
}
@end
