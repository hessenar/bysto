package bysto

// These tests cover the handling of nil input: nil input is accepted and returns
// nil, empty input returns an empty slice, and reading a never-set record returns
// ErrNotSet.

import (
	"bytes"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// assertValue checks that record index holds want, distinguishing nil from empty.
// assert.Equal treats []byte(nil) and []byte{} as different values.
func assertValue(t *testing.T, m *Manager, index int, want []byte) {
	t.Helper()
	got, err := m.Get(index)
	require.NoError(t, err)
	assert.Equal(t, want, got)
}

func assertNotSet(t *testing.T, m *Manager, index int) {
	t.Helper()
	got, err := m.Get(index)
	assert.ErrorIs(t, err, ErrNotSet)
	assert.Nil(t, got)
}

func TestManagerBehaviourTable(t *testing.T) {
	tests := []struct {
		name    string
		set     bool
		index   int
		value   []byte
		wantErr error
		entries int
	}{
		{"nil", true, 0, nil, nil, 1},
		{"empty", true, 0, []byte{}, nil, 1},
		{"data", true, 0, []byte("abc"), nil, 1},
		{"never set", false, 0, nil, ErrNotSet, 0},
		{"negative index", false, -1, nil, ErrOutOfBounds, 0},
		{"index past end", false, 1, nil, ErrOutOfBounds, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := newTestManager(1, 1, 16, 100)
			if tt.set {
				require.NoError(t, m.Set(tt.index, tt.value))
			}

			got, err := m.Get(tt.index)
			if tt.wantErr != nil {
				assert.ErrorIs(t, err, tt.wantErr)
				assert.ErrorContains(t, err, "record ")
			} else {
				assert.NoError(t, err)
			}
			assert.Equal(t, tt.value, got)
			assert.Equal(t, tt.entries, m.Stats().Entries)
		})
	}
}

func TestManagerTransitions(t *testing.T) {
	values := []struct {
		name  string
		value []byte
	}{
		{"nil", nil},
		{"empty", []byte{}},
		{"data", []byte("data")},
	}
	for _, to := range values {
		t.Run("never set to "+to.name, func(t *testing.T) {
			m := newTestManager(1, 4, 16, 100)
			assertNotSet(t, m, 0)
			require.NoError(t, m.Set(0, to.value))
			assertValue(t, m, 0, to.value)
		})
		for _, from := range values {
			t.Run(from.name+" to "+to.name, func(t *testing.T) {
				m := newTestManager(1, 4, 16, 100)
				require.NoError(t, m.Set(0, from.value))
				require.NoError(t, m.Set(0, to.value))
				assertValue(t, m, 0, to.value)
				assert.Equal(t, 1, m.Stats().Entries)
				assert.Equal(t, len(to.value), m.Stats().LiveBytes)
			})
		}
	}
}

func TestManagerNilAndEmptyTakeNoBytesOrReferences(t *testing.T) {
	m := newTestManager(2, 1, 4, 100)
	require.NoError(t, m.Set(0, nil))
	require.NoError(t, m.Set(1, []byte{}))

	assert.Zero(t, m.Stats().UsedBytes)
	assert.Empty(t, m.refs)
}

func TestManagerReplacingDataWithNilOrEmptyReleasesSection(t *testing.T) {
	for name, value := range map[string][]byte{"nil": nil, "empty": {}} {
		t.Run(name, func(t *testing.T) {
			m := newTestManager(1, 2, 16, 100)
			require.NoError(t, m.Set(0, []byte("data")))

			require.NoError(t, m.Set(0, value))

			// The orphaned section triggers a compaction, which drops its bytes.
			assert.Zero(t, m.Stats().UsedBytes)
			assert.Empty(t, m.refs)
			assertValue(t, m, 0, value)
		})
	}
}

func TestManagerStatesSurviveCompactionAndGrowth(t *testing.T) {
	m := newTestManager(5, 2, 10, 1000)
	require.NoError(t, m.Set(0, nil))
	require.NoError(t, m.Set(1, []byte{}))
	require.NoError(t, m.Set(3, []byte("aaaaaaaa")))

	check := func(data3 []byte) {
		t.Helper()
		assertValue(t, m, 0, nil)
		assertValue(t, m, 1, []byte{})
		assertNotSet(t, m, 2)
		assertValue(t, m, 3, data3)
	}

	// Record 3 moves to a new section, so the old one is orphaned and compacted.
	before := m.storage
	data := []byte("bbbbbbbb")
	require.NoError(t, m.Set(3, data))
	require.NotSame(t, before, m.storage)
	require.Equal(t, 2, m.storage.maxSections)
	check(data)

	// Two full sections of live data leave no room, so the section count grows.
	require.NoError(t, m.Set(4, []byte("cccccccc")))
	require.NoError(t, m.Set(4, []byte("dddddddd")))
	require.Greater(t, m.storage.maxSections, 2)
	check(data)
	assertValue(t, m, 4, []byte("dddddddd"))
	assert.Equal(t, 4, m.Stats().Entries)
}

func TestManagerFailedSetLeavesRecordUnchanged(t *testing.T) {
	m := newTestManager(2, 1, 4, 100)
	require.NoError(t, m.Set(0, nil))
	tooLarge := []byte("too large")

	assert.ErrorIs(t, m.Set(0, tooLarge), ErrDataTooLarge)
	assert.ErrorIs(t, m.Set(1, tooLarge), ErrDataTooLarge)

	assertValue(t, m, 0, nil)
	assertNotSet(t, m, 1)
	assert.Equal(t, 1, m.Stats().Entries)
}

func TestManagerStats(t *testing.T) {
	var (
		empty = []byte{}
		short = []byte("ab")
		long  = []byte("abcde")
	)
	tests := []struct {
		name    string
		values  [][]byte
		entries int
		minLen  int
		maxLen  int
		live    int
	}{
		{"no records", nil, 0, 0, 0, 0},
		{"only nil and empty", [][]byte{nil, empty}, 2, 0, 0, 0},
		{"nil first", [][]byte{nil, short, long}, 3, 0, 5, 7},
		{"nil last", [][]byte{long, short, nil}, 3, 0, 5, 7},
		{"empty first", [][]byte{empty, long, short}, 3, 0, 5, 7},
		{"empty in the middle", [][]byte{long, empty, short}, 3, 0, 5, 7},
		{"data ascending", [][]byte{short, long}, 2, 2, 5, 7},
		{"data descending", [][]byte{long, short}, 2, 2, 5, 7},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// One extra record stays never set and must not be counted.
			m := newTestManager(len(tt.values)+1, 4, 16, 100)
			for i, v := range tt.values {
				require.NoError(t, m.Set(i, v))
			}

			st := m.Stats()
			assert.Equal(t, len(tt.values)+1, st.Records)
			assert.Equal(t, tt.entries, st.Entries)
			assert.Equal(t, tt.minLen, st.MinLen)
			assert.Equal(t, tt.maxLen, st.MaxLen)
			assert.Equal(t, tt.live, st.LiveBytes)
		})
	}
}

// A Get concurrent with Set must see one complete value, never a state that does
// not match the other record arrays.
func TestManagerConcurrentStateChanges(t *testing.T) {
	const iterations = 500
	values := [][]byte{nil, {}, []byte("data")}

	m := newTestManager(1, 2, 16, 60)
	require.NoError(t, m.Set(0, nil))

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for j := 0; j < iterations; j++ {
			assert.NoError(t, m.Set(0, values[j%len(values)]))
		}
	}()
	go func() {
		defer wg.Done()
		for j := 0; j < iterations; j++ {
			got, err := m.Get(0)
			assert.NoError(t, err)
			valid := got == nil || len(got) == 0 || bytes.Equal(got, values[2])
			assert.True(t, valid, "unexpected value %q", got)
		}
	}()
	wg.Wait()
}
