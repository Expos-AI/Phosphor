// Command rescheck checks a built Phosphor.exe for what the code loads from
// its resources: the icon group with resource ID 2 (the tray, the window and
// the taskbar ask for that ID), holding a small image for the tray. A
// resource under a name instead of the ID still shows in Explorer, so
// without this a broken tray icon only shows up on a user's PC.
//
//	go run ./build/rescheck dist/Phosphor.exe
package main

import (
	"debug/pe"
	"encoding/binary"
	"fmt"
	"os"
)

const (
	rtGroupIcon = 14
	appIconID   = 2
)

func main() {
	if err := check(os.Args[1]); err != nil {
		fmt.Fprintln(os.Stderr, "rescheck:", err)
		os.Exit(1)
	}
	fmt.Println("rescheck: icon group #2 present with a 16 px image")
}

func check(path string) error {
	f, err := pe.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	sec := f.Section(".rsrc")
	if sec == nil {
		return fmt.Errorf("%s has no resources", path)
	}
	data, err := sec.Data()
	if err != nil {
		return err
	}
	u16 := func(o uint32) (uint16, error) {
		if int(o)+2 > len(data) {
			return 0, fmt.Errorf("resource data cut short")
		}
		return binary.LittleEndian.Uint16(data[o:]), nil
	}
	u32 := func(o uint32) (uint32, error) {
		if int(o)+4 > len(data) {
			return 0, fmt.Errorf("resource data cut short")
		}
		return binary.LittleEndian.Uint32(data[o:]), nil
	}
	// find returns the entry in the directory at dir with the numeric id
	// (or the first entry, for id < 0), and whether it is a subdirectory.
	find := func(dir uint32, id int) (uint32, bool, error) {
		named, err := u16(dir + 12)
		if err != nil {
			return 0, false, err
		}
		ids, err := u16(dir + 14)
		if err != nil {
			return 0, false, err
		}
		for i := uint32(0); i < uint32(named)+uint32(ids); i++ {
			e := dir + 16 + 8*i
			name, err := u32(e)
			if err != nil {
				return 0, false, err
			}
			off, err := u32(e + 4)
			if err != nil {
				return 0, false, err
			}
			if id < 0 || (name&0x80000000 == 0 && int(name) == id) {
				return off &^ 0x80000000, off&0x80000000 != 0, nil
			}
		}
		return 0, false, fmt.Errorf("no resource with ID %d", id)
	}
	types, _, err := find(0, rtGroupIcon)
	if err != nil {
		return fmt.Errorf("no icon groups: %w", err)
	}
	group, sub, err := find(types, appIconID)
	if err != nil || !sub {
		return fmt.Errorf("no icon group with ID %d (a named one doesn't count: the code loads it by ID)", appIconID)
	}
	lang, _, err := find(group, -1)
	if err != nil {
		return err
	}
	rva, err := u32(lang)
	if err != nil {
		return err
	}
	o := rva - sec.VirtualAddress
	n, err := u16(o + 4)
	if err != nil {
		return err
	}
	for i := uint32(0); i < uint32(n); i++ {
		if int(o+6+14*i) < len(data) && data[o+6+14*i] == 16 {
			return nil
		}
	}
	return fmt.Errorf("icon group %d has %d images, none 16 px", appIconID, n)
}
