// Package ico renders a Windows resource object (`.syso`) that carries one
// `.ico` file, so a cross-built executable has the icon the artwork defines.
//
// A `.syso` is a COFF object whose sections the Go linker copies into the image
// verbatim. The Windows loader finds resources through the `.rsrc` section's
// layout: a resource directory tree of type → name → language, each leaf a data
// entry that points at an RVA. Building that tree here means the build needs no
// auxiliary tool and no checked-in binary: `make icons` renders the artwork, and
// this package turns the result into the resource.
package ico

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
)

// Resource identifiers Windows looks for when it draws an executable's icon.
const (
	// GroupIconID names the RT_GROUP_ICON resource (the icon directory).
	GroupIconID = 1
	// FirstImageID names the first RT_ICON resource; the rest follow it.
	FirstImageID = 2

	rtIcon      = 3
	rtGroupIcon = 14
	langNeutral = 0
)

// iconImage is one entry of a `.ico` directory.
type iconImage struct {
	width, height int
	colourCount   int
	planes        int
	bitCount      int
	data          []byte
}

// WriteSyso writes the resource object for one icon file to outPath.
func WriteSyso(iconPath, outPath, arch string) error {
	raw, err := os.ReadFile(iconPath)
	if err != nil {
		return err
	}
	images, err := parseICO(raw)
	if err != nil {
		return err
	}
	section, err := buildResourceSection(images)
	if err != nil {
		return err
	}
	object, err := wrapCOFF(section, arch)
	if err != nil {
		return err
	}
	return os.WriteFile(outPath, object, 0o644)
}

// parseICO reads the icon directory and the images it names.
func parseICO(raw []byte) ([]iconImage, error) {
	if len(raw) < 6 {
		return nil, errors.New("ico: file is too short")
	}
	reserved := binary.LittleEndian.Uint16(raw[0:])
	kind := binary.LittleEndian.Uint16(raw[2:])
	count := binary.LittleEndian.Uint16(raw[4:])
	if reserved != 0 || kind != 1 {
		return nil, errors.New("ico: not an icon file")
	}
	if count == 0 {
		return nil, errors.New("ico: no images")
	}
	images := make([]iconImage, 0, count)
	for index := 0; index < int(count); index++ {
		base := 6 + index*16
		if len(raw) < base+16 {
			return nil, errors.New("ico: truncated directory")
		}
		entry := raw[base : base+16]
		size := binary.LittleEndian.Uint32(entry[8:])
		offset := binary.LittleEndian.Uint32(entry[12:])
		if uint64(offset)+uint64(size) > uint64(len(raw)) {
			return nil, fmt.Errorf("ico: image %d is outside the file", index)
		}
		width := int(entry[0])
		if width == 0 {
			width = 256
		}
		height := int(entry[1])
		if height == 0 {
			height = 256
		}
		images = append(images, iconImage{
			width: width, height: height,
			colourCount: int(entry[2]),
			planes:      int(binary.LittleEndian.Uint16(entry[4:])),
			bitCount:    int(binary.LittleEndian.Uint16(entry[6:])),
			data:        raw[offset : offset+size],
		})
	}
	return images, nil
}

// buildGroup renders the RT_GROUP_ICON payload of the whole directory.
func buildGroup(images []iconImage) []byte {
	group := make([]byte, 6, 6+14*len(images))
	binary.LittleEndian.PutUint16(group[2:], 1) // type: icon
	binary.LittleEndian.PutUint16(group[4:], uint16(len(images)))
	for index, entry := range images {
		record := make([]byte, 14)
		width, height := byte(entry.width), byte(entry.height)
		if entry.width >= 256 {
			width = 0
		}
		if entry.height >= 256 {
			height = 0
		}
		record[0] = width
		record[1] = height
		record[2] = byte(entry.colourCount)
		binary.LittleEndian.PutUint16(record[4:], uint16(entry.planes))
		binary.LittleEndian.PutUint16(record[6:], uint16(entry.bitCount))
		binary.LittleEndian.PutUint32(record[8:], uint32(len(entry.data)))
		binary.LittleEndian.PutUint16(record[12:], uint16(FirstImageID+index))
		group = append(group, record...)
	}
	return group
}

// buildResourceSection lays the `.rsrc` section out: the directory tree first,
// then each resource's data, each payload starting on a 4-byte boundary.
func buildResourceSection(images []iconImage) ([]byte, error) {
	if len(images) == 0 {
		return nil, errors.New("ico: no images")
	}
	group := buildGroup(images)

	type resource struct {
		resourceType uint16
		name         uint16
		payload      []byte
	}
	// The group icon comes first in the data area, then the images in the order
	// the directory lists them (Windows uses the first matching size).
	resources := []resource{{resourceType: rtGroupIcon, name: GroupIconID, payload: group}}
	for index, image := range images {
		resources = append(resources, resource{
			resourceType: rtIcon, name: uint16(FirstImageID + index), payload: image.data,
		})
	}

	iconCount := len(images)
	const typeCount = 2 // RT_ICON and RT_GROUP_ICON

	// Directory offsets.
	iconNames := 16 + 8*typeCount
	groupNames := iconNames + 8*iconCount
	iconLanguages := groupNames + 8*1
	groupLanguages := iconLanguages + 8*1
	dataEntries := groupLanguages + 8*1
	payloadStart := dataEntries + 16*len(resources)

	// Payload offsets, relative to the start of the section.
	offsets := make([]int, len(resources))
	offset := payloadStart
	for index, item := range resources {
		offsets[index] = offset
		offset += len(item.payload)
		if remainder := offset % 4; remainder != 0 {
			offset += 4 - remainder
		}
	}

	section := make([]byte, offset)
	put := func(at int, value uint32) { binary.LittleEndian.PutUint32(section[at:], value) }
	put16 := func(at int, value uint16) { binary.LittleEndian.PutUint16(section[at:], value) }

	// Root: header then one entry per resource type, each a subdirectory.
	put16(14, typeCount)
	put(16, rtIcon|0x80000000)
	put(20, uint32(iconNames))
	put(24, rtGroupIcon|0x80000000)
	put(28, uint32(groupNames))

	// Name level of the icon type: one entry per image, each a language level.
	for index := 0; index < iconCount; index++ {
		put(iconNames+index*8, uint32(FirstImageID+index))
		put(iconNames+index*8+4, uint32(iconLanguages|0x80000000))
	}
	put(groupNames, GroupIconID)
	put(groupNames+4, uint32(groupLanguages|0x80000000))

	// Language levels, one neutral entry each, pointing at the data entry.
	put(iconLanguages, langNeutral)
	put(iconLanguages+4, uint32(dataEntries+16)) // the group icon occupies the first entry
	put(groupLanguages, langNeutral)
	put(groupLanguages+4, uint32(dataEntries))

	// Data entries.
	for index, item := range resources {
		at := dataEntries + index*16
		put(at, uint32(offsets[index]))
		put(at+4, uint32(len(item.payload)))
		put(at+8, 0) // code page
		put(at+12, 0)
		copy(section[offsets[index]:], item.payload)
	}
	return section, nil
}
