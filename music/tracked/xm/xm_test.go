package xm

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"testing"
)

func xmFixture(t *testing.T, version uint16) []byte {
	t.Helper()
	var buf bytes.Buffer
	header := ModuleHeader{Reserved1A: 0x1a, VersionNumber: version, HeaderSize: 276, SongLength: 2, NumChannels: 1, NumPatterns: 2, NumInstruments: 2, DefaultSpeed: 6, DefaultTempo: 125}
	copy(header.IDText[:], "Extended Module: ")
	header.OrderTable[1] = 1
	if err := binary.Write(&buf, binary.LittleEndian, header); err != nil {
		t.Fatal(err)
	}
	patterns := func() {
		for idx, rows := range []int{1, 256} {
			if version == 0x0102 {
				buf.Write([]byte{8, 0, 0, 0, 0, byte(rows - 1)})
			} else {
				buf.Write([]byte{9, 0, 0, 0, 0, byte(rows), byte(rows >> 8)})
			}

			buf.Write([]byte{byte(rows + 2), byte((rows + 2) >> 8), 0x83, byte(49 + idx), byte(1 + idx)})
			buf.Write(bytes.Repeat([]byte{0x80}, rows-1))
		}
	}

	if version == 0x0104 {
		patterns()
	}

	payloads := [][]byte{{2, 3, 1}, {10, 0, 255, 255}}
	for idx, data := range payloads {
		var inst [263]byte
		binary.LittleEndian.PutUint32(inst[:], 263)
		inst[4], inst[27], inst[29] = byte('A'+idx), 1, 40
		buf.Write(inst[:])
		var sample [40]byte
		sample[0], sample[12], sample[14], sample[15] = byte(len(data)), 64, byte(idx<<4), 128
		buf.Write(sample[:])
		if version == 0x0104 {
			buf.Write(data)
		}
	}

	if version < 0x0104 {
		patterns()
		for _, data := range payloads {
			buf.Write(data)
		}
	}

	return buf.Bytes()
}

func TestXMStereoDeltas(t *testing.T) {
	for _, test := range []struct {
		flags     SampleFlags
		raw, want []byte
	}{
		{SampleFlagStereo, []byte{64, 192, 32, 0, 192, 64}, []byte{64, 0, 32, 0, 192, 0}},
		{SampleFlagStereo | SampleFlag16Bit, []byte{0, 64, 0, 192, 0, 32, 0, 0, 0, 192, 0, 64}, []byte{0, 64, 0, 0, 0, 32, 0, 0, 0, 192, 0, 0}},
	} {
		inst := InstrumentHeader{Samples: []SampleHeader{{Flags: test.flags, Length: uint32(len(test.raw))}}}
		if err := inst.readSamples(bytes.NewReader(test.raw)); err != nil {
			t.Fatal(err)
		}

		if got := inst.Samples[0].SampleData; !bytes.Equal(got, test.want) {
			t.Fatalf("flags %x: %v, want %v",
				test.flags,
				got,
				test.want)
		}

		inst.Samples[0].Length--
		if err := inst.readSamples(bytes.NewReader(test.raw)); err == nil {
			t.Fatal("accepted incomplete stereo frame")
		}
	}
}

func TestXMFileOrder(t *testing.T) {
	var reference *File
	for _, version := range []uint16{0x0104, 0x0103, 0x0102} {
		data := xmFixture(t, version)
		file, err := Read(bytes.NewBuffer(data))
		if err != nil {
			t.Fatalf("version %04x: %v",
				version,
				err)
		}

		if reference == nil {
			reference = file
		}

		if len(file.Instruments) != 2 || len(file.Patterns) != 2 || !reflect.DeepEqual(file.Instruments, reference.Instruments) {
			t.Fatalf("version %04x: incorrect instruments or pattern count",
				version)
		}

		for idx, want := range [][]byte{{2, 5, 6}, {10, 0, 9, 0}} {
			rows := file.Patterns[idx].Data
			if len(rows) != 1+255*idx || rows[0][0].Instrument != uint8(idx+1) || !reflect.DeepEqual(rows, reference.Patterns[idx].Data) {
				t.Fatalf("version %04x: pattern %d",
					version,
					idx)
			}

			if got := file.Instruments[idx].Samples[0].SampleData; !bytes.Equal(got, want) {
				t.Fatalf("version %04x instrument %d: got %v want %v",
					version,
					idx,
					got,
					want)
			}
		}

		if _, err := Read(bytes.NewReader(data[:len(data)-1])); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("version %04x: truncated data: %v",
				version,
				err)
		}
	}
}
