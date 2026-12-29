package invite

import (
	"errors"
	"strings"
	"testing"

	"github.com/honorens/tunvi/internal/vpn/profile"
)

const realityLink = "vless://12345678-9abc-4def-8123-456789abcdef@203-0-113-7.sslip.io:443" +
	"?encryption=mlkem768x25519plus.native.0rtt.AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0eHyA" +
	"&flow=xtls-rprx-vision&type=xhttp&path=%2Ffedcba9876543210fedcba9876543210%2F" +
	"&mode=auto&security=reality&sni=203-0-113-7.sslip.io&fp=firefox" +
	"&pbk=ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8&sid=0011223344556677&spx=%2F#tunvi-203-0-113-7.sslip.io"

func readSteps(steps []string) (profile.Profile, error) {
	var r DigitReader
	for _, step := range steps {
		if err := r.Add(step); err != nil {
			return profile.Profile{}, err
		}
	}
	return r.Profile()
}

func TestDigits(t *testing.T) {
	for name, tt := range map[string]struct {
		link  string
		steps int
	}{
		"usual":           {strings.Replace(realityLink, "&mode=auto&security=reality&sni=203-0-113-7.sslip.io&fp=firefox&pbk=ICEiIyQlJicoKSorLC0uLzAxMjM0NTY3ODk6Ozw9Pj8&sid=0011223344556677&spx=%2F", "&mode=packet-up&security=tls&sni=203-0-113-7.sslip.io&fp=firefox&alpn=h2%2Chttp%2F1.1&host=203-0-113-7.sslip.io", 1), 18},
		"reality":         {realityLink, 28},
		"own domain":      {strings.Replace(testLink, "#tunvi-test", "#tunvi-vpn.example.com", 1), 20},
		"own name":        {strings.Replace(testLink, "#tunvi-test", "#%D0%94%D0%BE%D0%BC", 1), 22},
		"other hosts":     {strings.Replace(strings.Replace(testLink, "sni=vpn", "sni=cdn", 1), "&host=vpn", "&host=web", 1), 27},
		"leading zero IP": {strings.ReplaceAll(realityLink, "203-0-113-7", "203-0-113-07"), 32},
	} {
		t.Run(name, func(t *testing.T) {
			want, err := profile.Parse(tt.link)
			if err != nil {
				t.Fatal(err)
			}
			steps, err := Digits(want)
			if err != nil {
				t.Fatal(err)
			}
			if len(steps) > tt.steps {
				t.Errorf("%d steps, want at most %d", len(steps), tt.steps)
			}
			got, err := readSteps(steps)
			if err != nil || got.Link() != want.Link() {
				t.Fatalf("the profile changed: %v", err)
			}
		})
	}
	if _, err := Digits(profile.Profile{}); err == nil {
		t.Error("an invalid profile has digits")
	}
}

func TestDigitsReportMistakesAtOnce(t *testing.T) {
	steps, err := Digits(testProfile(t))
	if err != nil {
		t.Fatal(err)
	}
	var r DigitReader
	for index, step := range steps {
		for i := range step {
			for digit := byte('0'); digit <= '9'; digit++ {
				if wrong := step[:i] + string(digit) + step[i+1:]; wrong != step && !errors.Is(r.Add(wrong), ErrDigits) {
					t.Fatalf("step %d accepts a wrong digit at %d", index, i)
				}
			}
			if i > 0 && step[i] != step[i-1] {
				if swapped := step[:i-1] + step[i:i+1] + step[i-1:i] + step[i+1:]; !errors.Is(r.Add(swapped), ErrDigits) {
					t.Fatalf("step %d accepts swapped digits at %d", index, i)
				}
			}
		}
		if index+1 < len(steps) && r.Add(steps[index+1]) == nil {
			t.Fatalf("step %d can be skipped", index)
		}
		if _, err := r.Profile(); err == nil {
			t.Fatal("an incomplete profile was accepted")
		}
		if err := r.Add(step); err != nil {
			t.Fatal(err)
		}
		if done, count := r.Progress(); done != index+1 || count != len(steps) {
			t.Fatalf("progress is %d of %d", done, count)
		}
	}
	if !r.Complete() || r.Add(steps[0]) == nil {
		t.Fatal("the reader takes more steps than it needs")
	}
	p, err := r.Profile()
	requireProfile(t, p, err)
}

func FuzzDigits(f *testing.F) {
	f.Add("012345678901234567890123456789")
	f.Fuzz(func(t *testing.T, text string) {
		var r DigitReader
		for i := 0; len(text) >= stepPayload; i++ {
			payload := text[:stepPayload]
			text = text[stepPayload:]
			if strings.Trim(payload, "0123456789") != "" || r.Add(payload+stepCheck(payload, i)) != nil {
				return
			}
		}
		_, _ = r.Profile() // must not panic
	})
}
