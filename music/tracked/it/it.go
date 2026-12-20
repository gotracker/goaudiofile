package it

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"

	"github.com/gotracker/goaudiofile/internal/util"
	"github.com/gotracker/goaudiofile/music/tracked/it/block"
)

var (
	// ErrInvalidFileFormat is for when an invalid file format is encountered
	ErrInvalidFileFormat = errors.New("invalid file format")
)

// File is an IT internal file representation
type File struct {
	Head               ModuleHeader
	OrderList          []uint8
	InstrumentPointers []ParaPointer32
	SamplePointers     []ParaPointer32
	PatternPointers    []ParaPointer32
	Instruments        []IMPIIntf
	Samples            []FullSample
	Patterns           []PackedPattern
	Blocks             []block.Block
	savedVersion       uint32
}

func (f *File) LastSavedVersion() uint32 { return f.savedVersion }

func savedVersion(data []byte, instruments int) uint32 {
	if bytes.HasPrefix(data, []byte("XTPM")) {
		data = data[4:]
		for len(data) >= 6 && !bytes.HasPrefix(data, []byte("STPM")) {
			size := int(binary.LittleEndian.Uint16(data[4:]))
			if instruments == 0 || size > (len(data)-6)/instruments {
				return 0
			}

			data = data[6+size*instruments:]
		}
	}

	if !bytes.HasPrefix(data, []byte("STPM")) {
		return 0
	}

	data = data[4:]
	var version uint32
	for len(data) >= 6 {
		code := binary.LittleEndian.Uint32(data)
		size := int(binary.LittleEndian.Uint16(data[4:]))
		if code&0x80808080 != 0 || code&0x60606060 == 0 || string(data[:4]) == "228\x04" || size > len(data)-6 {
			break
		}

		if string(data[:4]) == "VWSL" && size == 4 {
			if value := binary.LittleEndian.Uint32(data[6:]); value != 0 {
				version = value
			}
		}

		data = data[6+size:]
	}

	return version
}

// FullSample is a full sample, header + data
type FullSample struct {
	Header Sample
	Data   []byte
}

// Read reads an IT file from the reader `r` and creates an internal File representation
func Read(r io.Reader) (*File, error) {
	buffer := &bytes.Buffer{}
	if _, err := buffer.ReadFrom(r); err != nil {
		return nil, err
	}
	data := buffer.Bytes()

	fh, err := ReadModuleHeader(buffer)
	if err != nil {
		return nil, err
	}
	if util.GetString(fh.IMPM[:]) != "IMPM" {
		return nil, ErrInvalidFileFormat
	}

	f := File{
		Head:               *fh,
		OrderList:          make([]uint8, int(fh.OrderCount)),
		InstrumentPointers: make([]ParaPointer32, int(fh.InstrumentCount)),
		SamplePointers:     make([]ParaPointer32, int(fh.SampleCount)),
		PatternPointers:    make([]ParaPointer32, int(fh.PatternCount)),
		Instruments:        make([]IMPIIntf, 0),
		Samples:            make([]FullSample, 0),
		Patterns:           make([]PackedPattern, 0),
		Blocks:             make([]block.Block, 0),
	}
	if err := binary.Read(buffer, binary.LittleEndian, &f.OrderList); err != nil {
		return nil, err
	}
	if err := binary.Read(buffer, binary.LittleEndian, &f.InstrumentPointers); err != nil {
		return nil, err
	}
	if err := binary.Read(buffer, binary.LittleEndian, &f.SamplePointers); err != nil {
		return nil, err
	}
	if err := binary.Read(buffer, binary.LittleEndian, &f.PatternPointers); err != nil {
		return nil, err
	}

	// the earliest valid position to read from
	valPos := ParaPointer32(0x00C0 + len(f.OrderList) + len(f.InstrumentPointers)*4 + len(f.SamplePointers)*4 + len(f.PatternPointers)*4)

	metadataEnd := len(data)
	if f.Head.SpecialFlags.IsMessageAttached() && f.Head.MessageLength != 0 && f.Head.MessageOffset >= valPos {
		metadataEnd = min(metadataEnd, f.Head.MessageOffset.Offset())
	}

	for _, pointers := range [][]ParaPointer32{f.InstrumentPointers, f.SamplePointers, f.PatternPointers} {
		for _, ptr := range pointers {
			if ptr != 0 {
				if ptr < valPos || ptr.Offset() < 0 || ptr.Offset() > len(data) {
					return nil, ErrInvalidFileFormat
				}

				metadataEnd = min(metadataEnd, ptr.Offset())
			}
		}
	}

	if f.Head.SpecialFlags.IsHistoryIncluded() && metadataEnd-valPos.Offset() >= 2 {
		history := 2 + int(binary.LittleEndian.Uint16(data[valPos.Offset():]))*8
		if history <= metadataEnd-valPos.Offset() {
			valPos += ParaPointer32(history)
		}
	}

	if f.Head.Flags.IsReqEmbedMidi() || f.Head.SpecialFlags.IsEmbedMidi() {
		const midiSize = (9 + 16 + 128) * 32
		if metadataEnd-valPos.Offset() >= midiSize {
			valPos += midiSize
		}
	}

	nextValPos := valPos
blockReadLoop:
	for nextValPos.Offset() < metadataEnd {
		block, err := readBlock(data[:metadataEnd], nextValPos, f.Head.TrackerCompatVersion)
		if err != nil || block == nil {
			break blockReadLoop
		}

		blen := block.Length()
		if blen < 8 {
			break blockReadLoop
		}

		f.Blocks = append(f.Blocks, block)
		nextValPos += ParaPointer32(blen)

		if nextValPos.Offset() < len(data) {
			valPos = nextValPos
		}
	}

	extension := nextValPos.Offset()
	if f.Head.SpecialFlags.IsMessageAttached() && f.Head.MessageLength != 0 {
		start := f.Head.MessageOffset.Offset()
		if start >= 0 && start <= len(data)-int(f.Head.MessageLength) {
			extension = max(extension, start+int(f.Head.MessageLength))
		}
	}

	for _, ptr := range f.InstrumentPointers {
		if ptr < valPos {
			return nil, ErrInvalidFileFormat
		}

		impi, err := readIMPI(data, ptr, f.Head.TrackerCompatVersion)
		if err != nil {
			return nil, ErrInvalidFileFormat
		}

		f.Instruments = append(f.Instruments, impi)
		extension = max(extension, ptr.Offset()+binary.Size(impi))
	}

	for _, ptr := range f.SamplePointers {
		if ptr < valPos || ptr.Offset() > len(data) {
			return nil, ErrInvalidFileFormat
		}

		imps, err := readIMPS(data, ptr, f.Head.TrackerCompatVersion)
		if err != nil {
			return nil, ErrInvalidFileFormat
		}

		fs := FullSample{
			Header: *imps,
			Data:   make([]byte, 0),
		}

		extension = max(extension, ptr.Offset()+binary.Size(imps))

		if f.Head.TrackerVersion < 0x0214 {
			fs.Header.Flags &^= SampleFlagStereo
		}

		if fs.Header.Flags.DoesSampleExist() && fs.Header.Length > 0 {
			fs.Data, err = readSampleData(data, fs.Header)
			if err != nil {
				return nil, err
			}

			extension = max(extension, fs.Header.SamplePointer.Offset()+len(fs.Data))
		}

		f.Samples = append(f.Samples, fs)
	}

	for _, ptr := range f.PatternPointers {
		if ptr != 0 && (ptr < valPos || ptr.Offset() > len(data)) {
			return nil, ErrInvalidFileFormat
		}

		pat, err := readPackedPattern(data, ptr, f.Head.TrackerCompatVersion)
		if err != nil {
			return nil, ErrInvalidFileFormat
		}

		f.Patterns = append(f.Patterns, *pat)
		if ptr != 0 && ptr.Offset() <= len(data)-8 {
			extension = max(extension, ptr.Offset()+8+int(binary.LittleEndian.Uint16(data[ptr.Offset():])))
		}
	}

	if extension >= 0 && extension < len(data) {
		f.savedVersion = savedVersion(data[extension:], len(f.Instruments))
	}

	return &f, nil
}
