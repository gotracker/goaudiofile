package it

import (
	"bytes"
	"encoding/binary"
	"io"

	"github.com/gotracker/goaudiofile/internal/util"
)

// Sample is a sample from the IT format
type Sample struct {
	IMPS             [4]byte
	Filename         [12]byte
	Reserved10       [1]byte
	GlobalVolume     Volume
	Flags            SampleFlags
	Volume           Volume
	Name             [26]byte
	ConvertFlags     ConvertFlags
	DefaultPan       SamplePanValue
	Length           uint32
	LoopBegin        uint32
	LoopEnd          uint32
	C5Speed          uint32
	SustainLoopBegin uint32
	SustainLoopEnd   uint32
	SamplePointer    ParaPointer32
	VibratoSpeed     uint8
	VibratoDepth     uint8
	VibratoSweep     uint8
	VibratoType      uint8
}

// GetName returns a string representation of the data stored in the Name field
func (s *Sample) GetName() string {
	return util.GetString(s.Name[:])
}

// GetFilename returns a string representation of the data stored in the Filename field
func (s *Sample) GetFilename() string {
	return util.GetString(s.Filename[:])
}

func readIMPS(data []byte, ptr ParaPointer, cmwt uint16) (*Sample, error) {
	ofs := ptr.Offset()
	r := bytes.NewBuffer(data[ofs:])

	sample := Sample{}
	if err := binary.Read(r, binary.LittleEndian, &sample); err != nil {
		return nil, err
	}

	return &sample, nil
}

func readSampleData(data []byte, header Sample) ([]byte, error) {
	start := header.SamplePointer.Offset()
	if start < 0 || start > len(data) {
		return nil, io.ErrUnexpectedEOF
	}

	width, channels := 1, 1
	if header.Flags.Is16Bit() {
		width = 2
	}

	if header.Flags.IsStereo() {
		channels = 2
	}

	if !header.Flags.IsCompressed() {
		size := uint64(header.Length) * uint64(width*channels)
		if size > uint64(len(data)-start) {
			return nil, io.ErrUnexpectedEOF
		}

		return bytes.Clone(data[start : start+int(size)]), nil
	}

	end := start
	blockFrames := uint32(0x8000 / width)
	for channel := 0; channel < channels; channel++ {
		for left := header.Length; left > 0; left -= min(left, blockFrames) {
			if len(data)-end < 2 {
				return nil, io.ErrUnexpectedEOF
			}

			size := int(binary.LittleEndian.Uint16(data[end:]))
			end += 2
			if size == 0 || size > len(data)-end {
				return nil, ErrInvalidFileFormat
			}

			end += size
		}
	}

	return bytes.Clone(data[start:end]), nil
}
