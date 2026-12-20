package s3m

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestOPL2ChannelIDs(t *testing.T) {
	for slot := 0; slot < 9; slot++ {
		for _, enabled := range []bool{false, true} {
			setting := MakeChannelSetting(enabled, ChannelCategoryOPL2Melody, slot)
			if setting.IsEnabled() != enabled || int(setting.GetChannel()) != 16+slot || setting.GetChannel().GetChannelCategory() != ChannelCategoryOPL2Melody {
				t.Fatalf("slot %d: %02x",
					slot,
					setting)
			}
		}
	}

	if MakeChannelSetting(true, ChannelCategoryOPL2Drums, 0) != 25 {
		t.Fatal("percussion overlaps melodic slots")
	}
}

func TestOPL2KeyScale(t *testing.T) {
	for code, attenuation := range []float64{0, 3, 1.5, 6} {
		patch := OPL2Specs{Modulat1: uint8(code<<6) | 13, Carrier1: uint8(code<<6) | 23}
		for _, got := range []OPL2KSL{patch.ModulatorKeyScaleLevel(), patch.CarrierKeyScaleLevel()} {
			if int(got) != code || got.Attenuation() != attenuation {
				t.Fatalf("KSL %d: %d, %g dB/octave",
					code,
					got,
					got.Attenuation())
			}
		}
	}
}

func TestLongStereoSample(t *testing.T) {
	var raw bytes.Buffer
	header := ModuleHeader{SCRM: [4]byte{'S', 'C', 'R', 'M'}, InstrumentCount: 1}
	sample := SCRSDigiplayerHeader{Length: HiLo32{Hi: 1, Lo: 3}, Flags: SCRSFlagsStereo | SCRSFlags16Bit, MemSeg: ParaPointer24{Lo: 12}, SCRS: [4]byte{'S', 'C', 'R', 'S'}}
	for _, part := range []any{header, [32]ChannelSetting{}, ParaPointer16(7), [14]byte{}, SCRSHeader{Type: SCRSTypeDigiplayer}, sample} {
		if err := binary.Write(&raw, binary.LittleEndian, part); err != nil {
			t.Fatal(err)
		}
	}

	pcm := make([]byte, 65539*4)
	pcm[len(pcm)-1] = 77
	raw.Write(pcm)
	file, err := Read(bytes.NewReader(raw.Bytes()))
	if err != nil || len(file.Instruments) != 1 || !bytes.Equal(file.Instruments[0].Sample, pcm) {
		t.Fatalf("long stereo sample mismatch: %v",
			err)
	}

	if _, err := Read(bytes.NewReader(raw.Bytes()[:raw.Len()-1])); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("truncated sample: %v",
			err)
	}
}
