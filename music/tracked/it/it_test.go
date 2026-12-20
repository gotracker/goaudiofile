package it

import (
	"bytes"
	"encoding/binary"
	"slices"
	"testing"

	"github.com/gotracker/goaudiofile/music/tracked/it/block"
)

func moduleBytes(t *testing.T, parts ...any) []byte {
	t.Helper()
	var buf bytes.Buffer
	for _, part := range parts {
		if err := binary.Write(&buf, binary.LittleEndian, part); err != nil {
			t.Fatal(err)
		}
	}

	return buf.Bytes()
}

func TestStereoWriterVersion(t *testing.T) {
	for _, version := range []uint16{0x0213, 0x0214} {
		for _, width := range []int{1, 2} {
			head := ModuleHeader{IMPM: [4]byte{'I', 'M', 'P', 'M'}, TrackerVersion: version, TrackerCompatVersion: 0x0200, SampleCount: 1}
			sample := Sample{IMPS: [4]byte{'I', 'M', 'P', 'S'}, Flags: SampleFlagSampleExists | SampleFlagStereo, SamplePointer: 276, Length: 3}
			if width == 2 {
				sample.Flags |= SampleFlag16Bit
			}

			stereo := version >= 0x0214
			length := width * 3
			if stereo {
				length *= 2
			}

			data := []byte{64, 0, 32, 0, 192, 0, 16, 0, 0, 0, 240, 0}[:length]
			file, err := Read(bytes.NewReader(moduleBytes(t, head, uint32(196), sample, data)))
			if err != nil {
				t.Fatal(err)
			}

			if got := file.Samples[0]; got.Header.Flags.IsStereo() != stereo || !bytes.Equal(got.Data, data) {
				t.Fatalf("writer %04x width %d: %v",
					version,
					width,
					got)
			}
		}
	}
}

func TestSavedVersion(t *testing.T) {
	const version = uint32(0x01300600)
	extension := moduleBytes(t, []byte("STPM.RPB"), uint16(2), uint16(4), []byte("VWSL"), uint16(4), version)
	head := ModuleHeader{IMPM: [4]byte{'I', 'M', 'P', 'M'}, TrackerVersion: 0x5130, SampleCount: 1}
	sample := Sample{IMPS: [4]byte{'I', 'M', 'P', 'S'}, Flags: 1, SamplePointer: 276, Length: uint32(len(extension))}
	for _, compressed := range []bool{false, true} {
		payload := extension
		if compressed {
			sample.Flags |= SampleFlagCompressed
			payload = moduleBytes(t, uint16(len(extension)), extension)
		}

		for length := 0; length <= len(extension); length++ {
			raw := moduleBytes(t, head, uint32(196), sample, payload, extension[:length])
			file, err := Read(bytes.NewReader(raw))
			if err != nil {
				t.Fatal(err)
			}

			var want uint32
			if length == len(extension) {
				want = version
			}

			if file.LastSavedVersion() != want {
				t.Fatalf("packed %t length %d got %08x want %08x",
					compressed,
					length,
					file.LastSavedVersion(),
					want)
			}
		}
	}

	instrumentFields := moduleBytes(t, []byte("XTPM...R"), uint16(2), uint16(1), uint16(2), extension)
	if savedVersion(instrumentFields, 2) != version || savedVersion(instrumentFields, 3) != 0 || savedVersion(extension[4:], 0) != 0 {
		t.Fatal("wrong instrument extension boundary")
	}
}

func TestSavedVersionAfterInstrument(t *testing.T) {
	const version = uint32(0x01300600)
	head := ModuleHeader{IMPM: [4]byte{'I', 'M', 'P', 'M'}, TrackerCompatVersion: 0x0200, InstrumentCount: 1}
	ptr := ParaPointer32(binary.Size(head) + 4)
	instrument := [554]byte{'I', 'M', 'P', 'I'}
	songFields := moduleBytes(t, []byte("STPMVWSL"), uint16(4), version)
	instrumentFields := moduleBytes(t, []byte("XTPM...R"), uint16(2), uint16(1))
	for _, prefix := range [][]byte{nil, instrumentFields} {
		raw := moduleBytes(t, head, ptr, instrument, prefix, songFields)
		file, err := Read(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}

		if got := file.LastSavedVersion(); got != version {
			t.Errorf("instrument fields %t: got %08x, want %08x",
				len(prefix) != 0,
				got,
				version)
		}
	}
}

func TestPluginChunks(t *testing.T) {
	chunk := func(tag string, payload []byte) []byte {
		return moduleBytes(t, []byte(tag), uint32(len(payload)), payload)
	}

	slot := func(tag string, shell uint32, state []byte) []byte {
		return chunk(tag, moduleBytes(t, []byte("PtsV"), uint32(1234), [8]byte{}, shell, [108]byte{}, uint32(len(state)), state))
	}

	bad := make([]byte, 132)
	binary.LittleEndian.PutUint32(bad[128:], 0xffffffff)
	for flags := 0; flags < 4; flags++ {
		head := ModuleHeader{IMPM: [4]byte{'I', 'M', 'P', 'M'}, SpecialFlags: IMPMSpecialFlagHistoryIncluded}
		if flags&1 != 0 {
			head.Flags |= IMPMFlagReqEmbedMidi
		}

		if flags&2 != 0 {
			head.SpecialFlags |= IMPMSpecialFlagEmbedMidi
		}

		var midi []byte
		if flags != 0 {
			midi = bytes.Repeat([]byte{0x41}, 4896)
			copy(midi, slot("FX08", 0, nil))
		}

		raw := moduleBytes(t, head, uint16(1), [8]byte{}, midi, chunk("PNAM", make([]byte, 32)), chunk("CNAM", make([]byte, 20)),
			slot("FX00", 42, nil), chunk("FX13", make([]byte, 127)), chunk("FX14", bad), chunk("TEST", []byte{3}),
			slot("FX99", 43, []byte{9, 8}), slot("F100", 44, nil), slot("FX+1", 0, nil), slot("F023", 0, nil),
			slot("F249", 45, nil), slot("F250", 0, nil), chunk("CHFX", moduleBytes(t, []uint32{1, 0, 250})),
			chunk("STPM", nil), slot("FX07", 0, nil))
		file, err := Read(bytes.NewReader(raw))
		if err != nil {
			t.Fatal(err)
		}

		var slots []int
		var assignments []uint32
		for _, entry := range file.Blocks {
			switch item := entry.(type) {
			case *block.FX:
				number, ok := item.Identifier.PluginSlot()
				if !ok || item.PluginType != block.PluginTypeVST || item.ShellPluginID() != uint32(42+len(slots)) || number == 99 && !bytes.Equal(item.Data, []byte{9, 8}) || number != 99 && len(item.Data) != 0 {
					t.Fatalf("flags=%d slot %d: %+v",
						flags,
						number,
						item)
				}

				slots = append(slots, number)
			case *block.ChannelFX:
				assignments = item.ChannelPlugins()
			}
		}

		if !slices.Equal(slots, []int{0, 99, 100, 249}) || !slices.Equal(assignments, []uint32{1, 0, 250}) {
			t.Fatalf("flags=%d slots %v assignments %v",
				flags,
				slots,
				assignments)
		}
	}
}

func TestPackedSampleBoundaries(t *testing.T) {
	head := ModuleHeader{IMPM: [4]byte{'I', 'M', 'P', 'M'}, TrackerVersion: 0x215, SampleCount: 1}
	ptr := ParaPointer32(binary.Size(head) + 4)
	for _, test := range []struct {
		flags  SampleFlags
		frames uint32
		blocks int
	}{
		{0, 1, 1},
		{SampleFlagStereo, 2, 2},
		{SampleFlag16Bit, 0x4001, 2},
		{SampleFlagStereo, 0x8001, 4},
	} {
		sample := Sample{IMPS: [4]byte{'I', 'M', 'P', 'S'}, Flags: SampleFlagSampleExists | SampleFlagCompressed | test.flags, Length: test.frames}
		sample.SamplePointer = ptr + ParaPointer32(binary.Size(sample))
		packed := bytes.Repeat([]byte{3, 0, 1, 2, 3}, test.blocks)
		raw := moduleBytes(t, head, ptr, sample, packed)
		file, err := Read(bytes.NewReader(append(raw, 0xaa, 0xbb)))
		if err != nil || !bytes.Equal(file.Samples[0].Data, packed) {
			t.Fatalf("%+v: wrong packed span, err=%v",
				test,
				err)
		}

		if _, err := Read(bytes.NewReader(raw[:len(raw)-1])); err == nil {
			t.Fatalf("%+v accepted a truncated block",
				test)
		}
	}
}

func TestEmptyPatternPointer(t *testing.T) {
	head := ModuleHeader{IMPM: [4]byte{'I', 'M', 'P', 'M'}, OrderCount: 2, PatternCount: 2}
	second := ParaPointer32(binary.Size(head) + 10)
	for _, first := range []ParaPointer32{0, 1, second + 100} {
		raw := moduleBytes(t, head, []byte{0, 1}, first, second, uint16(1), uint16(1), uint32(0), byte(0))
		file, err := Read(bytes.NewReader(raw))
		if first != 0 {
			if err == nil {
				t.Fatalf("accepted invalid pattern pointer %d",
					first)
			}

			continue
		}

		if err != nil || file.Patterns[0].Rows != 64 || !bytes.Equal(file.Patterns[0].Data, make([]byte, 64)) || file.Patterns[1].Rows != 1 {
			t.Fatalf("wrong empty pattern or next pattern, err=%v",
				err)
		}
	}
}
