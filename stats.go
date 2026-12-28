package bysto

type Stats struct {
	Records       int // number of records the manager holds (len(lens))
	Entries       int // existing records, including nil and empty ones
	MinLen        int // shortest entry in bytes (0 for nil and empty), 0 when there are no entries
	MaxLen        int // longest entry in bytes, 0 when there are no entries
	LiveBytes     int // sum of lens of all entries
	UsedBytes     int // bytes occupied in storage sections, including unreferenced bytes
	CapacityBytes int // maxSections * sectionSize, the nominal capacity
	Sections      int // sections currently allocated
}

func (m *Manager) Stats() Stats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	st := Stats{
		Records:       len(m.lens),
		CapacityBytes: m.storage.maxSections * m.storage.size,
		Sections:      len(m.storage.sections),
	}
	for _, sec := range m.storage.sections {
		st.UsedBytes += len(sec)
	}
	for i, l := range m.lens {
		if m.state[i] == stateNotSet {
			continue
		}
		st.Entries++
		st.LiveBytes += int(l)
		if st.Entries == 1 || int(l) < st.MinLen {
			st.MinLen = int(l)
		}
		if int(l) > st.MaxLen {
			st.MaxLen = int(l)
		}
	}
	return st
}
