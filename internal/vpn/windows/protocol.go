package windows

import (
	"github.com/honorens/tunvi/internal/vpn"
	"github.com/honorens/tunvi/internal/vpn/profile"
)

const (
	wireMagic       = "TNV\x02"
	wireHeader      = len(wireMagic) + 1
	wireReply       = wireHeader + 2 + len(attemptID{})
	wireMax         = wireHeader + len(attemptID{}) + 1 + profile.MaxLinkBytes
	opQuery    byte = 1
	opStart    byte = 2
	opStop     byte = 3 // Cancel and disconnect both use exact attempt fencing.
)

func handleRequest(owner *tunnelOwner, data []byte) []byte {
	if len(data) < wireHeader || len(data) > wireMax || string(data[:len(wireMagic)]) != wireMagic {
		return nil
	}
	op := data[len(wireMagic)]
	body := data[wireHeader:]
	var id attemptID
	var state vpn.State
	var code vpn.Code
	switch op {
	case opQuery:
		if len(body) != 0 {
			return nil
		}
		id, state, code = owner.status()
	case opStart:
		if len(body) <= len(id)+1 {
			return nil
		}
		copy(id[:], body)
		p, err := profile.Parse(string(body[len(id)+1:]))
		if err != nil {
			code = vpn.CodeInvalidProfile
		} else {
			code = owner.start(id, vpn.Request{Profile: p, Policy: vpn.Policy(body[len(id)])})
		}
		id = attemptID{}
	case opStop:
		if len(body) != len(id) {
			return nil
		}
		copy(id[:], body)
		code = owner.stop(id)
		id = attemptID{}
	default:
		return nil
	}
	reply := make([]byte, wireReply)
	copy(reply, wireMagic)
	reply[len(wireMagic)] = op | 0x80
	reply[wireHeader] = byte(state)
	reply[wireHeader+1] = byte(code)
	copy(reply[wireHeader+2:], id[:])
	return reply
}
