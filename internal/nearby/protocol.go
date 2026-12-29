package nearby

import (
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"errors"
	"io"
	"net"
	"time"

	"filippo.io/cpace"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

// Both devices prove that they know the code with CPace, a password
// authenticated key exchange. Neither an eavesdropper nor a device in the
// middle can try codes offline: every guess needs a connection, and the
// sender only accepts a few of them.
//
//	receiver                          sender
//	hello, CPace message A   ──────▶
//	                         ◀──────  CPace message B
//	proof                    ──────▶  counts a wrong code
//	                         ◀──────  length, sealed profile
//	receipt                  ──────▶  done
const (
	hello          = "tunvi nearby 1\n"
	messageASize   = 16 + 32
	messageBSize   = 32
	proofSize      = chacha20poly1305.Overhead
	exchangeTime   = 10 * time.Second
	maxSealedBytes = profile.MaxLinkBytes + chacha20poly1305.Overhead
)

var errProtocol = errors.New("unexpected answer from a nearby device")

// channel seals the messages of one side. Each key seals a fixed number of
// messages, so the nonce is a small counter.
type channel struct {
	aead cipher.AEAD
	next byte
}

func (c *channel) nonce() []byte {
	nonce := make([]byte, chacha20poly1305.NonceSize)
	nonce[0] = c.next
	c.next++
	return nonce
}

func (c *channel) seal(text []byte) []byte { return c.aead.Seal(nil, c.nonce(), text, nil) }

func (c *channel) open(sealed []byte) ([]byte, error) {
	return c.aead.Open(nil, c.nonce(), sealed, nil)
}

func channels(shared []byte) (receiver, sender *channel, err error) {
	derive := func(side string) *channel {
		key, keyErr := hkdf.Expand(sha256.New, shared, hello+side, chacha20poly1305.KeySize)
		if keyErr != nil {
			err = keyErr
			return nil
		}
		aead, keyErr := chacha20poly1305.New(key)
		if keyErr != nil {
			err = keyErr
		}
		return &channel{aead: aead}
	}
	return derive("receiver"), derive("sender"), err
}

func contextInfo() *cpace.ContextInfo {
	return cpace.NewContextInfo("receiver", "sender", []byte(hello))
}

// receive asks the device behind conn for its profile.
func receive(conn net.Conn, code string) (profile.Profile, error) {
	if err := conn.SetDeadline(time.Now().Add(exchangeTime)); err != nil {
		return profile.Profile{}, err
	}
	message, state, err := cpace.Start(code, contextInfo())
	if err != nil {
		return profile.Profile{}, err
	}
	if _, err := conn.Write(append([]byte(hello), message...)); err != nil {
		return profile.Profile{}, err
	}
	answer := make([]byte, messageBSize)
	if _, err := io.ReadFull(conn, answer); err != nil {
		return profile.Profile{}, err
	}
	shared, err := state.Finish(answer)
	if err != nil {
		return profile.Profile{}, errProtocol
	}
	receiver, sender, err := channels(shared)
	if err != nil {
		return profile.Profile{}, err
	}
	if _, err := conn.Write(receiver.seal(nil)); err != nil {
		return profile.Profile{}, err
	}
	var size [2]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return profile.Profile{}, ErrCode // the sender closes the connection after a wrong proof
		}
		return profile.Profile{}, err
	}
	length := int(size[0])<<8 | int(size[1])
	if length > maxSealedBytes {
		return profile.Profile{}, errProtocol
	}
	sealed := make([]byte, length)
	if _, err := io.ReadFull(conn, sealed); err != nil {
		return profile.Profile{}, err
	}
	link, err := sender.open(sealed)
	if err != nil {
		return profile.Profile{}, ErrCode
	}
	p, err := profile.Parse(string(link))
	if err != nil {
		return profile.Profile{}, errProtocol
	}
	_, _ = conn.Write(receiver.seal(nil)) // the profile is here, whatever the sender learns
	return p, nil
}

// send answers one receiver. It returns ErrCode only for a wrong proof, the
// one case in which the other side learned something about the code.
func send(conn net.Conn, code string, p profile.Profile) error {
	if err := conn.SetDeadline(time.Now().Add(exchangeTime)); err != nil {
		return err
	}
	greeting := make([]byte, len(hello)+messageASize)
	if _, err := io.ReadFull(conn, greeting[:len(hello)]); err != nil {
		return err
	}
	if string(greeting[:len(hello)]) != hello {
		return errProtocol
	}
	if _, err := io.ReadFull(conn, greeting[len(hello):]); err != nil {
		return err
	}
	answer, shared, err := cpace.Exchange(code, contextInfo(), greeting[len(hello):])
	if err != nil {
		return errProtocol
	}
	receiver, sender, err := channels(shared)
	if err != nil {
		return err
	}
	if _, err := conn.Write(answer); err != nil {
		return err
	}
	proof := make([]byte, proofSize)
	if _, err := io.ReadFull(conn, proof); err != nil {
		return err
	}
	if _, err := receiver.open(proof); err != nil {
		return ErrCode
	}
	sealed := sender.seal([]byte(p.Link()))
	if _, err := conn.Write(append([]byte{byte(len(sealed) >> 8), byte(len(sealed))}, sealed...)); err != nil {
		return err
	}
	if _, err := io.ReadFull(conn, proof); err != nil {
		return err
	}
	if _, err := receiver.open(proof); err != nil {
		return errProtocol
	}
	return nil
}
