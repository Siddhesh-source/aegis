package load

import (
	"math/bits"
	"time"
)

// histogram counts durations in buckets that are at most 1/64 wide, so a
// percentile is at most 1.6% too high. It never drops one: a duration beyond
// the last bucket counts there, and max keeps its real size.
type histogram struct {
	counts [buckets]int64
	n      int64
	max    time.Duration
}

const (
	fine    = 64 // buckets for each doubling
	buckets = 40 * fine
)

func (h *histogram) add(d time.Duration) {
	d = max(d, 0)
	h.counts[bucket(uint64(d/time.Microsecond))]++
	h.n++
	h.max = max(h.max, d)
}

// bucket puts values below fine in one bucket each. Above, the leading bits
// choose.
func bucket(us uint64) int {
	if us < fine {
		return int(us)
	}
	shift := bits.Len64(us) - bits.Len64(fine)
	return min(buckets-1, (shift+1)*fine+int(us>>shift)-fine)
}

// upper is the largest duration in a bucket.
func upper(i int) time.Duration {
	if i < fine {
		return time.Duration(i) * time.Microsecond
	}
	shift := i/fine - 1
	return time.Duration((uint64(i%fine+fine+1)<<shift)-1) * time.Microsecond
}

func (h *histogram) merge(o *histogram) {
	for i, c := range o.counts {
		h.counts[i] += c
	}
	h.n += o.n
	h.max = max(h.max, o.max)
}

// percentile returns a duration that at least the share p of all did not
// exceed.
func (h *histogram) percentile(p float64) time.Duration {
	need := int64(p * float64(h.n))
	if float64(need) < p*float64(h.n) {
		need++
	}
	var seen int64
	for i, c := range h.counts {
		seen += c
		if c > 0 && seen >= need && i < buckets-1 {
			return min(upper(i), h.max)
		}
	}
	return h.max
}
