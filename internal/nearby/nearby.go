// Package nearby hands a connection profile to another device in the same
// local network. The sender shows a short code and waits; the receiver looks
// for it. Nothing leaves the local network, and no server is involved.
package nearby

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/netip"
	"strconv"
	"sync"
	"time"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

const (
	// CodeDigits is the length of a code. It holds only a secret, not an
	// address: the receiver tries every address of its small network.
	CodeDigits = 6

	port        = 28443 // below the ranges that systems use for outgoing connections
	maxGuesses  = 5     // for one code; then the sender shows another one
	maxCodes    = 3
	maxSessions = 8 // simultaneous connections to a sender

	dialTimeout   = 1200 * time.Millisecond
	dialers       = 96 // stays below the open file limit of phones
	searchTime    = 15 * time.Second
	wrongPause    = 1500 * time.Millisecond // before a wrong code is reported
	searchPause   = 300 * time.Millisecond
	maxHostBits   = 10 // larger networks are searched around the own address
	acceptRetries = 3
)

var (
	// ErrCode means that a device was found, but its code is another one.
	ErrCode = errors.New("the code of the nearby device is another one")
	// ErrNotFound means that no device in the local network is sending.
	ErrNotFound = errors.New("no nearby device is sending")
	// ErrNoNetwork means that this device is in no local network.
	ErrNoNetwork = errors.New("not connected to a local network")
	errGuesses   = errors.New("too many wrong codes")
)

// Networks returns the address of this device in each local network, with the
// prefix length of the network.
type Networks func() []netip.Prefix

// Send waits for a receiver and gives it the profile. It calls show with each
// new code, and returns nil as soon as one device has received the profile.
func Send(ctx context.Context, networks Networks, p profile.Profile, show func(code string)) error {
	if !p.IsValid() {
		return errProtocol
	}
	if len(local(networks())) == 0 {
		return ErrNoNetwork
	}
	var config net.ListenConfig
	listen := func() (net.Listener, error) {
		return config.Listen(ctx, "tcp4", ":"+strconv.Itoa(port))
	}
	return serve(ctx, listen, p, show)
}

func serve(ctx context.Context, listen func() (net.Listener, error), p profile.Profile, show func(string)) error {
	for range maxCodes {
		code, err := newCode()
		if err != nil {
			return err
		}
		show(code)
		if err := serveCode(ctx, listen, code, p); !errors.Is(err, errGuesses) {
			return err
		}
	}
	return errGuesses
}

func serveCode(parent context.Context, listen func() (net.Listener, error), code string, p profile.Profile) error {
	ctx, cancel := context.WithCancelCause(parent)
	var sessions sync.WaitGroup
	defer sessions.Wait()
	defer cancel(nil)

	var guard sync.Mutex
	guesses, delivered := 0, false
	slots := make(chan struct{}, maxSessions)
	answer := func(conn net.Conn) {
		defer sessions.Done()
		defer func() { <-slots }()
		defer conn.Close()
		defer context.AfterFunc(ctx, func() { conn.Close() })()
		// A guess is paid for before it is checked, so that simultaneous
		// connections cannot get more of them.
		guard.Lock()
		allowed := guesses < maxGuesses && !delivered
		if allowed {
			guesses++
		}
		guard.Unlock()
		if !allowed {
			return
		}
		err := send(conn, code, p)
		guard.Lock()
		defer guard.Unlock()
		switch {
		case err == nil:
			delivered = true
			cancel(errDelivered)
		case !errors.Is(err, ErrCode):
			guesses-- // nothing was learned about the code
		case guesses >= maxGuesses:
			cancel(errGuesses)
		}
	}

	failures := 0
	for {
		listener, err := listen()
		if err == nil {
			stop := context.AfterFunc(ctx, func() { listener.Close() })
			for {
				var conn net.Conn
				if conn, err = listener.Accept(); err != nil {
					break
				}
				failures = 0
				if !isLocal(conn.RemoteAddr()) {
					conn.Close()
					continue
				}
				select {
				case slots <- struct{}{}:
					sessions.Add(1)
					go answer(conn)
				default:
					conn.Close()
				}
			}
			stop()
			listener.Close()
		}
		// A phone takes the socket away while the app is in the background.
		if failures++; ctx.Err() == nil && failures > acceptRetries {
			return err
		}
		select {
		case <-ctx.Done():
			if cause := context.Cause(ctx); !errors.Is(cause, errDelivered) {
				return cause
			}
			return nil
		case <-time.After(searchPause):
		}
	}
}

var errDelivered = errors.New("delivered")

func newCode() (string, error) {
	limit := big.NewInt(1)
	for range CodeDigits {
		limit.Mul(limit, big.NewInt(10))
	}
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%0*d", CodeDigits, n), nil
}

// Receive looks for the device that shows the code and returns its profile.
func Receive(ctx context.Context, networks Networks, code string) (profile.Profile, error) {
	own := local(networks())
	if len(own) == 0 {
		return profile.Profile{}, ErrNoNetwork
	}
	var targets []string
	for _, host := range hosts(own) {
		targets = append(targets, netip.AddrPortFrom(host, port).String())
	}
	ctx, cancel := context.WithTimeout(ctx, searchTime)
	defer cancel()
	return search(ctx, targets, code)
}

type found struct {
	target  string
	profile profile.Profile
	err     error
}

// search repeats until the time is over: a phone answers late when it saves
// power, and the system may first ask for access to the local network.
func search(parent context.Context, targets []string, code string) (profile.Profile, error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	wrong := make(map[string]bool) // asked once: another try would cost a guess
	for {
		next, results := make(chan string), make(chan found)
		var workers sync.WaitGroup
		for range min(dialers, len(targets)) {
			workers.Go(func() {
				for target := range next {
					p, err := ask(ctx, target, code)
					results <- found{target, p, err}
				}
			})
		}
		pending := make([]string, 0, len(targets))
		for _, target := range targets {
			if !wrong[target] {
				pending = append(pending, target)
			}
		}
		go func() {
			for _, target := range pending {
				next <- target
			}
			close(next)
			workers.Wait()
			close(results)
		}()
		var result profile.Profile
		var report *time.Timer
		for r := range results {
			switch {
			case r.err == nil && !result.IsValid():
				result = r.profile
				cancel()
			case errors.Is(r.err, ErrCode):
				if len(wrong) == 0 {
					// Another sender may still have this code, but it answers soon.
					report = time.AfterFunc(wrongPause, cancel)
				}
				wrong[r.target] = true
			}
		}
		if report != nil {
			report.Stop()
		}
		if result.IsValid() {
			return result, nil
		}
		if len(wrong) > 0 && parent.Err() == nil {
			return profile.Profile{}, ErrCode
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return profile.Profile{}, ErrNotFound
			}
			return profile.Profile{}, ctx.Err()
		case <-time.After(searchPause):
		}
	}
}

func ask(ctx context.Context, target, code string) (profile.Profile, error) {
	dialer := net.Dialer{Timeout: dialTimeout}
	conn, err := dialer.DialContext(ctx, "tcp4", target)
	if err != nil {
		return profile.Profile{}, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { conn.Close() })()
	return receive(conn, code)
}
