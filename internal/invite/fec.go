package invite

import (
	"math"
	"math/bits"
)

// Forward error correction is the rate 1/3, constraint length 9 convolutional
// code used by IS-95 and CDMA2000 (free distance 18), terminated with zeros.
const (
	codeRate   = 3
	codeMemory = 8
	codeStates = 1 << codeMemory
)

var (
	codePolynomials = [codeRate]uint{0o557, 0o663, 0o711}

	// codeOutputs holds the coded bits for each 9-bit register value.
	codeOutputs = func() [2 * codeStates][codeRate]uint8 {
		var table [2 * codeStates][codeRate]uint8
		for register := range table {
			for i, polynomial := range codePolynomials {
				table[register][i] = uint8(bits.OnesCount(uint(register)&polynomial) & 1)
			}
		}
		return table
	}()
)

// codedBits returns the number of coded bits for a message of size bytes.
func codedBits(size int) int { return codeRate * (8*size + codeMemory) }

func encodeFEC(message []byte) []uint8 {
	coded := make([]uint8, 0, codedBits(len(message)))
	register := 0
	push := func(bit int) {
		register = (register<<1 | bit) & (2*codeStates - 1)
		coded = append(coded, codeOutputs[register][:]...)
	}
	for _, b := range message {
		for i := 7; i >= 0; i-- {
			push(int(b>>i) & 1)
		}
	}
	for range codeMemory {
		push(0)
	}
	return coded
}

// decodeFEC finds the most likely message of size bytes with the Viterbi
// algorithm. Positive soft values favor a one, negative values a zero, and
// their magnitude is the confidence.
func decodeFEC(soft []float64, size int) []byte {
	steps := 8*size + codeMemory
	// One decision bit per state and step: the bit shifted out of the
	// register on the better of the two paths into that state.
	decisions := make([][codeStates / 64]uint64, steps)
	var scores, next [codeStates]float64
	for i := 1; i < codeStates; i++ {
		scores[i] = math.Inf(-1) // The encoder starts in state zero.
	}
	for step := range steps {
		received := soft[codeRate*step:][:codeRate]
		for state := range codeStates {
			best, oldest := math.Inf(-1), 0
			for bit := range 2 {
				register := bit<<codeMemory | state
				score := scores[register>>1]
				for i, one := range codeOutputs[register] {
					if one == 1 {
						score += received[i]
					} else {
						score -= received[i]
					}
				}
				if score > best {
					best, oldest = score, bit
				}
			}
			next[state] = best
			decisions[step][state/64] |= uint64(oldest) << (state % 64)
		}
		scores = next
	}

	message := make([]byte, size)
	state := 0 // The tail returns the encoder to state zero.
	for step := steps - 1; step >= 0; step-- {
		if step < 8*size {
			message[step/8] |= byte(state&1) << (7 - step%8)
		}
		oldest := int(decisions[step][state/64]>>(state%64)) & 1
		state = (oldest<<codeMemory | state) >> 1
	}
	return message
}
