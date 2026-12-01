package pluginplatform

import (
	"math/bits"
	"sort"
)

// The matcher reads the text once, left to right. For each value it keeps
// the states of every writing under way as bit sets over how many bytes of
// the value are matched (bit j: j bytes), grouped by how many more bytes of
// text than of value they have read so far (d: what escapes took). Each
// written unit is taken both as itself and as what it encodes, so every way
// of writing a value, and any mix of them, is followed at once: a byte of
// text costs a few word operations per value and per group, never a walk
// along the value from each place it could start.
//
// A unit is at most 12 bytes of text (a surrogate pair), so the states that
// are ahead of the current place fit a ring of 13.

const unitRing = 13

// maxUnitBytes is how many bytes of text one byte of value takes at most
// (\u00XX); a value of n bytes is written in at most this times n.
const maxUnitBytes = 6

type bitset []uint64

// stateGroup is the states at one place that have read d more bytes of
// text than of value. Only its words lo..hi may be nonzero (none when lo >
// hi), so a group of a few states costs a few words, however long the
// value.
type stateGroup struct {
	d      int
	bits   bitset
	lo, hi int
}

func (g *stateGroup) empty() bool { return g.lo > g.hi }

func (g *stateGroup) set(i int) {
	w := i >> 6
	g.bits[w] |= 1 << (uint(i) & 63)
	g.lo, g.hi = min(g.lo, w), max(g.hi, w)
}

// add ORs src, nonzero only in words lo..hi, into the group.
func (g *stateGroup) add(src bitset, lo, hi int) {
	for i := lo; i <= hi; i++ {
		g.bits[i] |= src[i]
	}
	g.lo, g.hi = min(g.lo, lo), max(g.hi, hi)
}

// highest is the highest state, or -1.
func (g *stateGroup) highest() int {
	for i := g.hi; i >= g.lo; i-- {
		if g.bits[i] != 0 {
			return i*64 + 63 - bits.LeadingZeros64(g.bits[i])
		}
	}
	return -1
}

type stateSlot struct {
	groups []*stateGroup
	index  map[int]*stateGroup
}

// valueMatcher follows one value.
type valueMatcher struct {
	value []byte
	words int
	masks [256]bitset // bit j: value[j] is that byte; nil when none is
	slots [unitRing]stateSlot
	pool  []*stateGroup
	live  int // groups in the slots
	found []span
	// unit is the mask of a decoded unit, probe and seen scratch sets.
	unit, probe, seen bitset
}

type span struct{ start, end int }

func newValueMatcher(value string) *valueMatcher {
	m := &valueMatcher{value: []byte(value), words: (len(value) + 1 + 63) / 64}
	for j, c := range m.value {
		if m.masks[c] == nil {
			m.masks[c] = make(bitset, m.words)
		}
		m.masks[c][j>>6] |= 1 << (uint(j) & 63)
	}
	m.unit, m.probe, m.seen = make(bitset, m.words), make(bitset, m.words), make(bitset, m.words)
	return m
}

// group is the states at position with offset d, made if need be.
func (m *valueMatcher) group(position, d int) *stateGroup {
	slot := &m.slots[position%unitRing]
	if slot.index == nil {
		slot.index = map[int]*stateGroup{}
	}
	if g, ok := slot.index[d]; ok {
		return g
	}
	var g *stateGroup
	if n := len(m.pool); n > 0 {
		g, m.pool = m.pool[n-1], m.pool[:n-1]
	} else {
		g = &stateGroup{bits: make(bitset, m.words)}
	}
	g.d, g.lo, g.hi = d, m.words, -1
	slot.index[d] = g
	slot.groups = append(slot.groups, g)
	m.live++
	return g
}

func (m *valueMatcher) release(g *stateGroup) {
	if !g.empty() {
		clear(g.bits[g.lo : g.hi+1])
	}
	m.pool = append(m.pool, g)
	m.live--
}

func (m *valueMatcher) clearSlot(position int) {
	slot := &m.slots[position%unitRing]
	for _, g := range slot.groups {
		m.release(g)
	}
	slot.groups = slot.groups[:0]
	clear(slot.index)
}

// dedupe keeps each state only in the group that began earliest (the
// largest offset): a later start reaching the same state lies inside it,
// and goes on alike. Groups left empty are dropped.
func (m *valueMatcher) dedupe(slot *stateSlot) {
	if len(slot.groups) < 2 {
		return
	}
	sort.Slice(slot.groups, func(a, b int) bool { return slot.groups[a].d > slot.groups[b].d })
	lo, hi := m.words, -1
	kept := slot.groups[:0]
	for _, g := range slot.groups {
		newLo, newHi := m.words, -1
		for i := g.lo; i <= g.hi; i++ {
			if i >= lo && i <= hi {
				g.bits[i] &^= m.seen[i]
			}
			if g.bits[i] != 0 {
				newLo, newHi = min(newLo, i), i
			}
		}
		for i := g.lo; i <= g.hi; i++ {
			m.seen[i] |= g.bits[i]
		}
		lo, hi = min(lo, g.lo), max(hi, g.hi)
		g.lo, g.hi = newLo, newHi
		if g.empty() {
			delete(slot.index, g.d)
			m.release(g)
			continue
		}
		kept = append(kept, g)
	}
	if lo <= hi {
		clear(m.seen[lo : hi+1])
	}
	slot.groups = kept
}

// step puts into m.probe the states of g that read k more bytes of value
// matching mask, moved on by k, and reports the words it set.
func (m *valueMatcher) step(g *stateGroup, mask bitset, k uint) (lo, hi int) {
	lo, hi = m.words, -1
	var carry uint64
	last := min(g.hi+1, m.words-1)
	for i := g.lo; i <= last; i++ {
		w := uint64(0)
		if i <= g.hi {
			w = g.bits[i] & mask[i]
		}
		out := w<<k | carry
		carry = w >> (64 - k)
		if out != 0 {
			m.probe[i] = out
			lo, hi = min(lo, i), i
		}
	}
	return lo, hi
}

// unitMask sets m.unit to the states j from which value[j:] begins with
// decoded, and reports whether there is one.
func (m *valueMatcher) unitMask(decoded []byte) bool {
	if len(decoded) > len(m.value) {
		return false
	}
	for t, c := range decoded {
		mask := m.masks[c]
		if mask == nil {
			return false
		}
		if t == 0 {
			copy(m.unit, mask)
			continue
		}
		// bit j survives when value[j+t] is c: mask shifted down by t.
		var carry uint64
		for i := len(m.unit) - 1; i >= 0; i-- {
			w := mask[i]
			m.unit[i] &= w>>uint(t) | carry
			carry = w << (64 - uint(t))
		}
	}
	for _, w := range m.unit {
		if w != 0 {
			return true
		}
	}
	return false
}

// finish takes the writings complete at position: they are found.
func (m *valueMatcher) finish(position int) {
	n := len(m.value)
	w, bit := n>>6, uint64(1)<<(uint(n)&63)
	for _, g := range m.slots[position%unitRing].groups {
		if w >= g.lo && w <= g.hi && g.bits[w]&bit != 0 {
			g.bits[w] &^= bit
			m.found = append(m.found, span{position - n - g.d, position})
		}
	}
}

// earliest is where the earliest writing still under way at position began,
// or -1.
func (m *valueMatcher) earliest(position int) int {
	first := -1
	for _, g := range m.slots[position%unitRing].groups {
		if j := g.highest(); j >= 0 {
			if start := position - j - g.d; first < 0 || start < first {
				first = start
			}
		}
	}
	return first
}

// scan finds every writing of the values in data. Unless final, it also
// reports from where data must be kept back for writings still under way
// (len(data) when none is).
func scan(data []byte, matchers []*valueMatcher, final bool) int {
	hold := len(data)
	keep := func(start int) {
		if start >= 0 && start < hold {
			hold = start
		}
	}
	var starts [256]bool
	for _, m := range matchers {
		starts[m.value[0]] = true
	}
	starts['%'], starts['+'], starts['\\'] = true, true, true
	live := 0
	for p := 0; p < len(data); p++ {
		c := data[p]
		if live == 0 && !starts[c] {
			continue
		}
		var decoded []byte
		var size int
		var incomplete, escape, unitRead bool
		live = 0
		for _, m := range matchers {
			m.finish(p)
			if m.value[0] == c || c == '%' || c == '+' || c == '\\' {
				m.group(p, 0).set(0)
			}
			slot := &m.slots[p%unitRing]
			if len(slot.groups) == 0 {
				live += m.live
				continue
			}
			if !unitRead {
				decoded, size, incomplete = unitAt(data, p)
				escape = !incomplete && (size > 1 || decoded[0] != c)
				unitRead = true
			}
			if incomplete && !final {
				keep(m.earliest(p))
			}
			literal := m.masks[c]
			coded := escape && m.unitMask(decoded)
			m.dedupe(slot)
			for _, g := range slot.groups {
				if literal != nil {
					if lo, hi := m.step(g, literal, 1); lo <= hi {
						m.group(p+1, g.d).add(m.probe, lo, hi)
						clear(m.probe[lo : hi+1])
					}
				}
				if coded {
					if lo, hi := m.step(g, m.unit, uint(len(decoded))); lo <= hi {
						m.group(p+size, g.d+size-len(decoded)).add(m.probe, lo, hi)
						clear(m.probe[lo : hi+1])
					}
				}
			}
			m.clearSlot(p)
			live += m.live
		}
	}
	end := len(data)
	for _, m := range matchers {
		m.finish(end)
		if !final {
			keep(m.earliest(end))
		}
		for p := end; p < end+unitRing; p++ {
			m.clearSlot(p)
		}
	}
	return hold
}

// merged sorts spans and joins those that overlap or touch.
func merged(spans []span) []span {
	sort.Slice(spans, func(a, b int) bool { return spans[a].start < spans[b].start })
	var out []span
	for _, s := range spans {
		if n := len(out); n > 0 && s.start <= out[n-1].end {
			if s.end > out[n-1].end {
				out[n-1].end = s.end
			}
			continue
		}
		out = append(out, s)
	}
	return out
}

// redactState carries what a stream redacted so far over to its next part.
type redactState struct {
	matchers []*valueMatcher
	// cover is, for the first bytes kept back, the value covering each
	// (its index, or -1), as writings found before decided.
	cover []int32
	// inRun is whether the last byte written was replaced; named the
	// values whose placeholder that run of replaced bytes already shows.
	inRun bool
	named []bool
}

func newRedactState(secrets []Secret) *redactState {
	state := &redactState{named: make([]bool, len(secrets))}
	for _, secret := range secrets {
		state.matchers = append(state.matchers, newValueMatcher(secret.Value))
	}
	return state
}

// maxHold is the most a stream keeps back: the longest a value may be
// written, and a unit cut off at the end.
func maxHold(secrets []Secret) int {
	longest := 0
	for _, secret := range secrets {
		longest = max(longest, len(secret.Value))
	}
	return maxUnitBytes*longest + unitRing
}

// redactWith replaces every value written in data. Every byte that is part
// of some writing of a value is replaced: a run of such bytes shows each
// value's placeholder once, in the order the values first appear in it, the
// longer value first where both do. Unless final, it keeps back the tail
// from where the earliest writing still under way began.
func redactWith(data []byte, secrets []Secret, state *redactState, final bool) (out, rest []byte) {
	hold := scan(data, state.matchers, final)
	if !final {
		hold = max(hold, len(data)-maxHold(secrets))
	} else {
		hold = len(data)
	}
	cover := make([]int32, len(data))
	for i := range cover {
		cover[i] = -1
	}
	copy(cover, state.cover)
	for k, m := range state.matchers {
		for _, s := range merged(m.found) {
			for x := max(s.start, 0); x < s.end && x < len(data); x++ {
				if cover[x] < 0 || int32(k) < cover[x] {
					cover[x] = int32(k)
				}
			}
		}
		m.found = m.found[:0]
	}
	buf := make([]byte, 0, hold)
	for x := 0; x < hold; x++ {
		k := cover[x]
		if k < 0 {
			if state.inRun {
				state.inRun = false
				clear(state.named)
			}
			buf = append(buf, data[x])
			continue
		}
		state.inRun = true
		if !state.named[k] {
			state.named[k] = true
			buf = append(buf, secrets[k].Placeholder...)
		}
	}
	state.cover = append(state.cover[:0], cover[hold:]...)
	return buf, data[hold:]
}

// redact replaces every value written in data, as one whole text when final.
func redact(data []byte, secrets []Secret, final bool) (out, rest []byte) {
	if len(secrets) == 0 {
		return data, nil
	}
	return redactWith(data, secrets, newRedactState(secrets), final)
}
