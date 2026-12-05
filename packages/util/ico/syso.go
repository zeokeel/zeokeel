// A `.syso` is a COFF object: an 20-byte file header, a symbol table with one
// entry per section, and the raw section data. The Go linker reads it only when
// the target is Windows, so the writer is built for every host and refuses a
// non-Windows architecture.

package ico

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// machineFor is the COFF machine id of a Go architecture.
func machineFor(arch string) (uint16, error) {
	switch arch {
	case "amd64":
		return 0x8664, nil
	case "arm64":
		return 0xaa64, nil
	case "386":
		return 0x14c, nil
	case "arm":
		return 0x1c0, nil
	}
	return 0, fmt.Errorf("ico: unsupported Windows architecture %q", arch)
}

// wrapCOFF turns the `.rsrc` section into a one-section COFF object.
//
// The Go linker reads every `.syso` through its own COFF reader, which requires
// a well-formed symbol table and string table after the raw section data: one
// symbol names the section (type IMAGE_SYM_TYPE_SECTION, value 0, section -2),
// and the string table holds at least its own 4-byte length.
func wrapCOFF(section []byte, arch string) ([]byte, error) {
	machine, err := machineFor(arch)
	if err != nil {
		return nil, err
	}
	if len(section) == 0 {
		return nil, errors.New("ico: empty resource section")
	}

	const (
		fileHeaderSize    = 20
		sectionHeaderSize = 40
		symbolTableSize   = 18
		stringTableSize   = 4
		rawPointer        = fileHeaderSize + sectionHeaderSize
	)
	padded := section
	if remainder := len(padded) % 4; remainder != 0 {
		padded = append(append([]byte{}, padded...), make([]byte, 4-remainder)...)
	}
	symbolOffset := rawPointer + len(padded)

	write := make([]byte, rawPointer+len(padded)+symbolTableSize+stringTableSize)

	// File header.
	binary.LittleEndian.PutUint16(write[0:], machine)
	binary.LittleEndian.PutUint16(write[2:], 1)                    // one section
	binary.LittleEndian.PutUint32(write[4:], 0)                    // timestamp: reproducible builds
	binary.LittleEndian.PutUint32(write[8:], uint32(symbolOffset)) // pointer to the symbol table
	binary.LittleEndian.PutUint32(write[12:], 1)                   // number of symbols
	binary.LittleEndian.PutUint16(write[16:], 0)                   // optional header size
	binary.LittleEndian.PutUint16(write[18:], 0)                   // characteristics

	// Section header: `.rsrc` carrying initialized read-only data.
	copy(write[fileHeaderSize:], ".rsrc\x00\x00\x00")
	binary.LittleEndian.PutUint32(write[fileHeaderSize+8:], uint32(len(padded)))  // virtual size
	binary.LittleEndian.PutUint32(write[fileHeaderSize+12:], 0)                   // virtual address: the linker assigns it
	binary.LittleEndian.PutUint32(write[fileHeaderSize+16:], uint32(len(padded))) // raw data size
	binary.LittleEndian.PutUint32(write[fileHeaderSize+20:], rawPointer)          // raw data pointer
	binary.LittleEndian.PutUint32(write[fileHeaderSize+36:], sectInitData|sectRead|sectAlign4)

	// Section data.
	copy(write[rawPointer:], padded)

	// Symbol: the section's own name, short form (8 bytes) in the symbol entry.
	copy(write[symbolOffset:], ".rsrc\x00\x00\x00")
	binary.LittleEndian.PutUint32(write[symbolOffset+8:], 0)  // value
	binary.LittleEndian.PutUint16(write[symbolOffset+12:], 1) // section number
	binary.LittleEndian.PutUint16(write[symbolOffset+14:], 0) // type
	write[symbolOffset+16] = 3                                // storage class: static
	write[symbolOffset+17] = 0                                // auxiliary count

	// String table: its own length, with no entries.
	binary.LittleEndian.PutUint32(write[symbolOffset+symbolTableSize:], stringTableSize)
	return write, nil
}

// Section characteristics (winnt.h).
const (
	sectInitData uint32 = 0x00000040
	sectRead     uint32 = 0x40000000
	sectAlign4   uint32 = 0x00300000
)
