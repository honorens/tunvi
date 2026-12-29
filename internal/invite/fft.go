package invite

import (
	"math"
	"math/bits"
	"math/cmplx"
)

// fft is an in-place radix-2 transform of a fixed power-of-two size.
type fft struct {
	twiddles []complex128
}

func newFFT(size int) fft {
	twiddles := make([]complex128, size/2)
	for i := range twiddles {
		twiddles[i] = cmplx.Rect(1, -2*math.Pi*float64(i)/float64(size))
	}
	return fft{twiddles}
}

func (f fft) forward(x []complex128) {
	size := 2 * len(f.twiddles)
	shift := 64 - bits.TrailingZeros(uint(size))
	for i := range x {
		if j := int(bits.Reverse64(uint64(i)) >> shift); i < j {
			x[i], x[j] = x[j], x[i]
		}
	}
	for half := 1; half < size; half *= 2 {
		stride := size / (2 * half)
		for block := 0; block < size; block += 2 * half {
			lower, upper := x[block:block+half], x[block+half:block+2*half]
			for i := range lower {
				a, b := lower[i], upper[i]*f.twiddles[i*stride]
				lower[i], upper[i] = a+b, a-b
			}
		}
	}
}

// inverse is unscaled: inverse(forward(x)) is len(x)*x.
func (f fft) inverse(x []complex128) {
	for i, v := range x {
		x[i] = cmplx.Conj(v)
	}
	f.forward(x)
	for i, v := range x {
		x[i] = cmplx.Conj(v)
	}
}
