package engine

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"net/netip"
	"strings"

	"github.com/honorens/tunvi/internal/vpn/profile"
	"github.com/xtls/xray-core/app/dispatcher"
	"github.com/xtls/xray-core/app/policy"
	"github.com/xtls/xray-core/app/proxyman"
	xinbound "github.com/xtls/xray-core/app/proxyman/inbound"
	xoutbound "github.com/xtls/xray-core/app/proxyman/outbound"
	"github.com/xtls/xray-core/app/stats"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/core/configpb"
	"github.com/xtls/xray-core/core/runtime"
	"github.com/xtls/xray-core/proxy"
	"github.com/xtls/xray-core/proxy/tun"
	"github.com/xtls/xray-core/proxy/vless"
	vlessout "github.com/xtls/xray-core/proxy/vless/outbound"
	"github.com/xtls/xray-core/transport/internet"
	"github.com/xtls/xray-core/transport/internet/reality"
	"github.com/xtls/xray-core/transport/internet/splithttp"
	"github.com/xtls/xray-core/transport/internet/tls"
	"google.golang.org/protobuf/proto"
)

const outboundTag = "tunvi-proxy"

func buildOutbound(p profile.Profile, endpoint netip.AddrPort) (*configpb.OutboundHandlerConfig, error) {
	settings := p.Connection()
	// For the native 0-RTT format, Xray's typed account takes only the key
	// segment and the 0-RTT flag. Xray implements the protocol and crypto.
	key, ok := strings.CutPrefix(settings.Encryption, "mlkem768x25519plus.native.0rtt.")
	if !p.IsValid() || !ok || !isUnicastIPv4(endpoint.Addr()) || endpoint.Port() != p.Port() {
		return nil, errConfig
	}
	account := &vless.Account{Id: settings.ID, Flow: vless.XRV, Encryption: key, Seconds: 1}
	vnext := &protocol.ServerEndpoint{
		Address: xnet.NewIPOrDomain(xnet.IPAddress(endpoint.Addr().AsSlice())),
		Port:    uint32(endpoint.Port()),
		User:    &protocol.User{Account: serial.ToTypedMessage(account)},
	}
	var security proto.Message
	switch settings.Security {
	case "tls":
		security = &tls.Config{
			ServerName: settings.SNI, Fingerprint: "firefox",
			NextProtocol: []string{"h2", "http/1.1"},
		}
	case "reality":
		publicKey, keyErr := base64.RawURLEncoding.DecodeString(settings.PublicKey)
		shortID, idErr := hex.DecodeString(settings.ShortID)
		if keyErr != nil || len(publicKey) != 32 || idErr != nil || len(shortID) != 8 {
			return nil, errConfig
		}
		security = &reality.Config{
			ServerName: settings.SNI, Fingerprint: "firefox", PublicKey: publicKey, ShortId: shortID,
			SpiderX: "/", SpiderY: make([]int64, 10),
		}
	default:
		return nil, errConfig
	}
	securitySettings := serial.ToTypedMessage(security)
	http := &splithttp.Config{
		Host: settings.HTTPHost, Path: settings.Path, Mode: settings.Mode,
		UplinkHTTPMethod:    "POST",
		UplinkDataPlacement: splithttp.PlacementAuto,
		UplinkDataKey:       "X-Data",
		Xmux: &splithttp.XmuxConfig{
			MaxConnections:   &splithttp.RangeConfig{From: 3, To: 3},
			HMaxRequestTimes: &splithttp.RangeConfig{From: 600, To: 900},
			HMaxReusableSecs: &splithttp.RangeConfig{From: 1800, To: 3000},
		},
	}
	stream := &internet.StreamConfig{
		ProtocolName: "xhttp",
		TransportSettings: []*internet.TransportConfig{
			{ProtocolName: "xhttp", Settings: serial.ToTypedMessage(http)},
		},
		SecurityType:     securitySettings.Type,
		SecuritySettings: []*serial.TypedMessage{securitySettings},
		// Kept as a unique pointer by the outbound's parsed stream settings.
		// The protected dialer uses its identity to match the owning engine.
		SocketSettings: &internet.SocketConfig{},
	}
	return &configpb.OutboundHandlerConfig{
		Tag:            outboundTag,
		SenderSettings: serial.ToTypedMessage(&proxyman.SenderConfig{StreamSettings: stream}),
		ProxySettings:  serial.ToTypedMessage(&vlessout.Config{Vnext: vnext}),
	}, nil
}

// Assemble only the components the embedded tunnel uses. In particular, do
// not reload Xray CLI environment settings, start listeners, or install a
// resolver or a fallback outbound.
func assemble(ctx context.Context, config *configpb.OutboundHandlerConfig, gate *dialGate) (*runtime.Instance, *tun.Handler, error) {
	instance := runtime.NewInstance(ctx)
	instance.Policy = new(policy.Instance)
	instance.Stats = new(stats.Instance)
	var err error
	instance.Outbound, err = xoutbound.New(instance.Ctx, nil)
	if err != nil {
		_ = instance.Close()
		return nil, nil, errStartup
	}
	dispatch := new(dispatcher.DefaultDispatcher)
	dispatch.Init(instance.Outbound, nil, instance.Policy, instance.Stats, nil)
	instance.Dispatcher = dispatch
	instance.AddComponents(instance.Policy, instance.Stats, dispatch, instance.Outbound)

	out, err := xoutbound.NewHandler(instance.Ctx, config, instance.Policy, instance.Stats,
		func(ctx context.Context, message *serial.TypedMessage) (proxy.Outbound, proto.Message, error) {
			settings := new(vlessout.Config)
			if err := proto.Unmarshal(message.Value, settings); err != nil {
				return nil, nil, errConfig
			}
			settingsKey := xoutbound.FromContext(ctx).StreamSettings.SocketSettings
			if settingsKey == nil {
				return nil, nil, errConfig
			}
			gate.register(settingsKey)
			handler, err := vlessout.New(ctx, settings)
			return handler, settings, err
		})
	if err != nil {
		_ = instance.Close()
		return nil, nil, errStartup
	}
	if err := instance.Outbound.AddHandler(instance.Ctx, out); err != nil {
		_ = out.Close()
		_ = instance.Close()
		return nil, nil, errStartup
	}
	inbound := &xinbound.AlwaysOnInboundHandler{
		Tag: "tunvi-packets",
		SniffingRequest: session.SniffingRequest{
			Enabled:                        true,
			RouteOnly:                      true,
			OverrideDestinationForProtocol: []string{"http", "tls", "quic"},
		},
	}
	handler, err := tun.New(xinbound.ContextWithHandler(instance.Ctx, inbound), &tun.Config{})
	if err != nil {
		_ = instance.Close()
		return nil, nil, errStartup
	}
	return instance, handler, nil
}
