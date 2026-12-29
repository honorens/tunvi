package invite

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

// A profile can be typed by hand as a series of short steps. Digits are on
// every keyboard, whatever its language. A step is ten decimal digits of one
// large number, followed by two check digits that also cover the position of
// the step, so that a typing mistake is reported at once.
//
// The number holds only the values that differ between servers, in a mixed
// radix. The first two digits of the first step are the number of steps.
const (
	// StepDigits is the number of digits in a step.
	StepDigits = stepPayload + 2

	stepPayload = 10
	maxSteps    = 99
	checkRadix  = 97

	encryptionPrefix = "mlkem768x25519plus.native.0rtt."
	labelPrefix      = "tunvi-"
	// The domain that the installer uses for a server without its own name.
	automaticDomain = ".sslip.io"
	domainAlphabet  = "abcdefghijklmnopqrstuvwxyz0123456789-."
)

var (
	// ErrDigits reports a step that was not typed correctly.
	ErrDigits = errors.New("the digits do not match")

	errLongProfile = errors.New("the profile is too long to be typed")
)

// Digits returns the confidential profile as steps of StepDigits digits.
func Digits(p profile.Profile) ([]string, error) {
	if !p.IsValid() {
		return nil, errLink
	}
	var fields numberWriter
	if err := writeProfile(&fields, p); err != nil {
		return nil, err
	}
	number := fields.number()
	number.Mul(number, big.NewInt(checksumRadix)).Add(number, big.NewInt(int64(checksum(p))))
	text := number.String()
	count := (len(text) + 2 + stepPayload - 1) / stepPayload
	if count > maxSteps {
		return nil, errLongProfile
	}
	text = fmt.Sprintf("%02d%0*s", count, count*stepPayload-2, text)
	steps := make([]string, count)
	for i := range steps {
		payload := text[i*stepPayload:][:stepPayload]
		steps[i] = payload + stepCheck(payload, i)
	}
	return steps, nil
}

// stepCheck returns the two digits that make a step valid at its position.
func stepCheck(payload string, index int) string {
	n, _ := strconv.ParseInt(payload, 10, 64) // always decimal digits
	return fmt.Sprintf("%02d", checkRadix-(n*100+int64(index)+1)%checkRadix)
}

// DigitReader collects the steps of a profile in their order.
type DigitReader struct {
	text  strings.Builder
	count int
}

// Add accepts the next step, or returns ErrDigits and stays unchanged.
func (r *DigitReader) Add(step string) error {
	if len(step) != StepDigits || strings.Trim(step, "0123456789") != "" || r.Complete() {
		return ErrDigits
	}
	payload, index := step[:stepPayload], r.text.Len()/stepPayload
	if step[stepPayload:] != stepCheck(payload, index) {
		return ErrDigits
	}
	if index == 0 {
		count, _ := strconv.Atoi(payload[:2])
		if count == 0 {
			return ErrDigits
		}
		r.count = count
	}
	r.text.WriteString(payload)
	return nil
}

// Progress returns the number of accepted steps and of all steps. The latter
// is zero until the first step was accepted.
func (r *DigitReader) Progress() (done, count int) { return r.text.Len() / stepPayload, r.count }

// Complete reports whether all steps were accepted.
func (r *DigitReader) Complete() bool {
	return r.count > 0 && r.text.Len() == r.count*stepPayload
}

// Profile decodes the collected steps.
func (r *DigitReader) Profile() (profile.Profile, error) {
	if !r.Complete() {
		return profile.Profile{}, ErrDigits
	}
	number, ok := new(big.Int).SetString(r.text.String()[2:], 10)
	if !ok {
		return profile.Profile{}, ErrDigits
	}
	sum := new(big.Int)
	number.DivMod(number, big.NewInt(checksumRadix), sum)
	p, err := readProfile(&numberReader{number})
	if err != nil || sum.Int64() != int64(checksum(p)) {
		return profile.Profile{}, ErrDigits
	}
	return p, nil
}

// A domain is built from an IPv4 address or spelled out.
const (
	domainText = iota
	domainAutomatic
	domainKinds
)

func writeProfile(w *numberWriter, p profile.Profile) error {
	c := p.Connection()
	id, err := hex.DecodeString(strings.ReplaceAll(c.ID, "-", ""))
	if err != nil {
		return errLink
	}
	key, err := base64.RawURLEncoding.DecodeString(strings.TrimPrefix(c.Encryption, encryptionPrefix))
	if err != nil {
		return errLink
	}
	path, err := hex.DecodeString(strings.Trim(c.Path, "/"))
	if err != nil {
		return errLink
	}
	w.domain(p.Host())
	w.optionalDomain(c.SNI, p.Host())
	w.bytes(id)
	w.bytes(key)
	w.bytes(path)
	reality := c.Security == "reality"
	w.flag(reality)
	if reality {
		public, err := base64.RawURLEncoding.DecodeString(c.PublicKey)
		if err != nil {
			return errLink
		}
		short, err := hex.DecodeString(c.ShortID)
		if err != nil {
			return errLink
		}
		w.bytes(public)
		w.bytes(short)
	} else {
		w.optionalDomain(c.HTTPHost, p.Host())
	}
	derived := p.Label() == labelPrefix+p.Host()
	w.flag(derived)
	if !derived {
		w.add(int64(len(p.Label())), profile.MaxLinkBytes)
		w.bytes([]byte(p.Label()))
	}
	return nil
}

func readProfile(r *numberReader) (profile.Profile, error) {
	host := r.domain()
	sni := r.optionalDomain(host)
	id, key, path := hex.EncodeToString(r.bytes(16)), r.bytes(32), r.bytes(16)
	reality := r.flag()
	var security string
	if reality {
		public, short := r.bytes(32), r.bytes(8)
		security = "&mode=auto&security=reality&sni=" + sni + "&fp=firefox&pbk=" +
			base64.RawURLEncoding.EncodeToString(public) + "&sid=" + hex.EncodeToString(short) + "&spx=%2F"
	} else {
		security = "&mode=packet-up&security=tls&sni=" + sni + "&fp=firefox&alpn=h2%2Chttp%2F1.1&host=" +
			r.optionalDomain(host)
	}
	label := labelPrefix + host
	if !r.flag() {
		label = string(r.bytes(min(r.next(profile.MaxLinkBytes), maxSteps*stepPayload)))
	}
	if r.Sign() != 0 {
		return profile.Profile{}, ErrDigits
	}
	// The same order and escaping as in setup.sh. Parse validates every value.
	return profile.Parse("vless://" + id[:8] + "-" + id[8:12] + "-" + id[12:16] + "-" + id[16:20] + "-" + id[20:] +
		"@" + host + ":443?encryption=" + encryptionPrefix + base64.RawURLEncoding.EncodeToString(key) +
		"&flow=xtls-rprx-vision&type=xhttp&path=%2F" + hex.EncodeToString(path) + "%2F" + security +
		"#" + url.PathEscape(label))
}

// checksum covers the meaning of a profile rather than the order or escaping
// of the parameters in its original link.
func checksum(p profile.Profile) uint16 {
	c := p.Connection()
	return crc16(strings.Join([]string{
		p.Host(), p.Label(), c.ID, c.Encryption, c.Security, c.SNI, c.HTTPHost, c.Path, c.Mode, c.PublicKey, c.ShortID,
	}, "\n"))
}

const checksumRadix = 1 << 16

// crc16 is CRC-16/CCITT-FALSE.
func crc16(text string) uint16 {
	crc := uint16(0xffff)
	for i := range len(text) {
		crc ^= uint16(text[i]) << 8
		for range 8 {
			carry := crc&0x8000 != 0
			crc <<= 1
			if carry {
				crc ^= 0x1021
			}
		}
	}
	return crc
}

func automaticAddress(domain string) (netip.Addr, bool) {
	name, ok := strings.CutSuffix(domain, automaticDomain)
	if !ok {
		return netip.Addr{}, false
	}
	address, err := netip.ParseAddr(strings.ReplaceAll(name, "-", "."))
	return address, err == nil && address.Is4() && automaticName(address) == domain
}

func automaticName(address netip.Addr) string {
	return strings.ReplaceAll(address.String(), ".", "-") + automaticDomain
}

// numberWriter collects values together with the number of possible ones.
type numberWriter struct{ values, radixes []int64 }

func (w *numberWriter) add(value, radix int64) {
	w.values, w.radixes = append(w.values, value), append(w.radixes, radix)
}

// number folds the values so that the first one is the first to be read.
func (w *numberWriter) number() *big.Int {
	n := new(big.Int)
	for i := len(w.values) - 1; i >= 0; i-- {
		n.Mul(n, big.NewInt(w.radixes[i])).Add(n, big.NewInt(w.values[i]))
	}
	return n
}

func (w *numberWriter) flag(set bool) {
	value := int64(0)
	if set {
		value = 1
	}
	w.add(value, 2)
}

func (w *numberWriter) bytes(data []byte) {
	for _, b := range data {
		w.add(int64(b), 256)
	}
}

func (w *numberWriter) domain(name string) {
	if address, ok := automaticAddress(name); ok {
		w.add(domainAutomatic, domainKinds)
		w.bytes(address.AsSlice())
		return
	}
	w.add(domainText, domainKinds)
	w.add(int64(len(name)), 256)
	for i := range len(name) {
		w.add(int64(strings.IndexByte(domainAlphabet, name[i])), int64(len(domainAlphabet)))
	}
}

func (w *numberWriter) optionalDomain(name, usual string) {
	w.flag(name == usual)
	if name != usual {
		w.domain(name)
	}
}

type numberReader struct{ *big.Int }

func (r *numberReader) next(radix int64) int {
	digit := new(big.Int)
	r.DivMod(r.Int, big.NewInt(radix), digit)
	return int(digit.Int64())
}

func (r *numberReader) flag() bool { return r.next(2) == 1 }

func (r *numberReader) bytes(n int) []byte {
	data := make([]byte, n)
	for i := range data {
		data[i] = byte(r.next(256))
	}
	return data
}

func (r *numberReader) domain() string {
	if r.next(domainKinds) == domainAutomatic {
		return automaticName(netip.AddrFrom4([4]byte(r.bytes(4))))
	}
	name := make([]byte, r.next(256))
	for i := range name {
		name[i] = domainAlphabet[r.next(int64(len(domainAlphabet)))]
	}
	return string(name)
}

func (r *numberReader) optionalDomain(usual string) string {
	if r.flag() {
		return usual
	}
	return r.domain()
}
