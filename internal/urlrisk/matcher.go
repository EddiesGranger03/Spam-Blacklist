package urlrisk

import "math/bits"

// matcher finds which of a fixed word list occur in a string, in ONE pass and without allocating (Aho-Corasick built
// as a full transition table). A strings.Contains loop over ~75 words costs ~75 passes; this costs one.
type matcher struct {
	words []string
	class [256]uint8 // byte -> column of the table; 0 = a byte that occurs in no word (resets to the root)
	ncls  int
	next  []int32   // state*ncls + class -> state
	out   []wordSet // words that end in this state (including through suffix links)
	hit   []bool    // out[state] is not empty (checked per byte, cheaper than merging empty sets)
}

// wordSet is a bit set over the word list (at most 128 words).
type wordSet [2]uint64

func (s *wordSet) add(i int)       { s[i>>6] |= 1 << (i & 63) }
func (s *wordSet) merge(o wordSet) { s[0] |= o[0]; s[1] |= o[1] }
func (s wordSet) count() int       { return bits.OnesCount64(s[0]) + bits.OnesCount64(s[1]) }

// newMatcher builds the automaton. Words must be lower-case ASCII; matching folds ASCII case.
func newMatcher(words []string) *matcher {
	if len(words) > 128 {
		panic("urlrisk: too many keywords")
	}

	m := &matcher{words: words, ncls: 1}

	for _, w := range words {
		for i := 0; i < len(w); i++ {
			if m.class[w[i]] == 0 {
				m.class[w[i]] = uint8(m.ncls) // #nosec G115 -- at most 256 distinct bytes, keywords use far fewer
				m.ncls++
			}
		}
	}

	for b := byte('a'); b <= 'z'; b++ {
		m.class[b-'a'+'A'] = m.class[b]
	}

	// Trie.
	trie := []map[uint8]int32{{}}
	m.out = []wordSet{{}}

	for wi, w := range words {
		s := int32(0)

		for i := 0; i < len(w); i++ {
			c := m.class[w[i]]

			n, ok := trie[s][c]
			if !ok {
				n = int32(len(trie)) // #nosec G115 -- a few hundred states
				trie[s][c] = n
				trie = append(trie, map[uint8]int32{})
				m.out = append(m.out, wordSet{})
			}

			s = n
		}

		m.out[s].add(wi)
	}

	// Breadth-first: fill the transition table, following failure links.
	m.next = make([]int32, len(trie)*m.ncls)
	fail := make([]int32, len(trie))
	queue := []int32{0}

	for len(queue) > 0 {
		s := queue[0]
		queue = queue[1:]

		for c := 1; c < m.ncls; c++ {
			child, ok := trie[s][uint8(c)] // #nosec G115 -- c < ncls <= 256

			var viaFail int32
			if s != 0 {
				viaFail = m.next[int(fail[s])*m.ncls+c]
			}

			if !ok {
				m.next[int(s)*m.ncls+c] = viaFail
				continue
			}

			m.next[int(s)*m.ncls+c] = child
			fail[child] = viaFail
			m.out[child].merge(m.out[viaFail])
			queue = append(queue, child)
		}
	}

	m.hit = make([]bool, len(m.out))
	for i, o := range m.out {
		m.hit[i] = o != wordSet{}
	}

	return m
}

// find adds to found every word occurring in s.
func (m *matcher) find(s string, found *wordSet) {
	state, ncls := 0, m.ncls

	for i := 0; i < len(s); i++ {
		state = int(m.next[state*ncls+int(m.class[s[i]])])
		if m.hit[state] {
			found.merge(m.out[state])
		}
	}
}
