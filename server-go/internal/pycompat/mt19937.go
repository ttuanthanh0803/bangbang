package pycompat

import (
	"sync"
)

// CPython 3.x MT19937 constants matching Modules/_randommodule.c.
const (
	mtN         = 624
	mtM         = 397
	mtMatrixA   = 0x9908b0df
	mtUpperMask = 0x80000000
	mtLowerMask = 0x7fffffff
)

// PythonRandom reproduces CPython's random.Random(seed) MT19937 sequence,
// including Optional Float64 override queues matching tools/golden_capture/combat_runner.py.
type PythonRandom struct {
	mu        sync.Mutex
	mt        [mtN]uint32
	index     int
	overrides []float64
}

// NewPythonRandom constructs a CPython-identical random.Random(seed) generator.
func NewPythonRandom(seed int64, overrides []float64) *PythonRandom {
	r := &PythonRandom{
		overrides: append([]float64(nil), overrides...),
	}
	r.Seed(seed)
	return r
}

// Seed resets the MT19937 state matching CPython 3's Random.seed(int).
func (r *PythonRandom) Seed(seed int64) {
	r.mu.Lock()
	defer r.mu.Unlock()

	var u uint64
	if seed < 0 {
		u = uint64(-seed)
	} else {
		u = uint64(seed)
	}
	var key []uint32
	for u > 0 {
		key = append(key, uint32(u&0xffffffff))
		u >>= 32
	}
	if len(key) == 0 {
		key = []uint32{0}
	}
	r.initByArray(key)
}

func (r *PythonRandom) initGenrand(s uint32) {
	r.mt[0] = s
	for i := 1; i < mtN; i++ {
		r.mt[i] = 1812433253*(r.mt[i-1]^(r.mt[i-1]>>30)) + uint32(i)
	}
	r.index = mtN
}

func (r *PythonRandom) initByArray(key []uint32) {
	r.initGenrand(19650218)
	i, j := 1, 0
	k := mtN
	if len(key) > k {
		k = len(key)
	}
	for ; k > 0; k-- {
		r.mt[i] = (r.mt[i] ^ ((r.mt[i-1] ^ (r.mt[i-1] >> 30)) * 1664525)) + key[j] + uint32(j)
		i++
		j++
		if i >= mtN {
			r.mt[0] = r.mt[mtN-1]
			i = 1
		}
		if j >= len(key) {
			j = 0
		}
	}
	for k = mtN - 1; k > 0; k-- {
		r.mt[i] = (r.mt[i] ^ ((r.mt[i-1] ^ (r.mt[i-1] >> 30)) * 1566083941)) - uint32(i)
		i++
		if i >= mtN {
			r.mt[0] = r.mt[mtN-1]
			i = 1
		}
	}
	r.mt[0] = 0x80000000
}

func (r *PythonRandom) genrandInt32() uint32 {
	if r.index >= mtN {
		var kk int
		mag01 := [2]uint32{0, mtMatrixA}
		for kk = 0; kk < mtN-mtM; kk++ {
			y := (r.mt[kk] & mtUpperMask) | (r.mt[kk+1] & mtLowerMask)
			r.mt[kk] = r.mt[kk+mtM] ^ (y >> 1) ^ mag01[y&1]
		}
		for ; kk < mtN-1; kk++ {
			y := (r.mt[kk] & mtUpperMask) | (r.mt[kk+1] & mtLowerMask)
			r.mt[kk] = r.mt[kk+(mtM-mtN)] ^ (y >> 1) ^ mag01[y&1]
		}
		y := (r.mt[mtN-1] & mtUpperMask) | (r.mt[0] & mtLowerMask)
		r.mt[mtN-1] = r.mt[mtM-1] ^ (y >> 1) ^ mag01[y&1]
		r.index = 0
	}
	y := r.mt[r.index]
	r.index++
	y ^= y >> 11
	y ^= (y << 7) & 0x9d2c5680
	y ^= (y << 15) & 0xefc60000
	y ^= y >> 18
	return y
}

// Float64 returns a 53-bit IEEE float in [0.0, 1.0) matching CPython random.Random.random().
func (r *PythonRandom) Float64() float64 {
	r.mu.Lock()
	defer r.mu.Unlock()

	if len(r.overrides) > 0 {
		v := r.overrides[0]
		r.overrides = r.overrides[1:]
		return v
	}
	a := r.genrandInt32() >> 5
	b := r.genrandInt32() >> 6
	return (float64(a)*67108864.0 + float64(b)) * (1.0 / 9007199254740992.0)
}

// Intn returns a uniform integer in [0, n) matching Python's random.choice selection via int(random() * n).
func (r *PythonRandom) Intn(n int) int {
	if n <= 1 {
		return 0
	}
	idx := int(r.Float64() * float64(n))
	if idx >= n {
		idx = n - 1
	}
	if idx < 0 {
		idx = 0
	}
	return idx
}
