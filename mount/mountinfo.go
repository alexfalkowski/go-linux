//go:build linux

package mount

import "github.com/alexfalkowski/go-linux/v7/internal/mountinfo"

func decodeInfo(buffer []byte) (Info, error) {
	record, err := mountinfo.Decode(buffer)
	if err != nil {
		return Info{}, err
	}

	// Fixed offsets in Linux 7.0's struct statmount. String and array fields
	// store offsets relative to the variable part following the 512-byte header.
	// https://github.com/torvalds/linux/blob/v7.0/include/uapi/linux/mount.h
	info := Info{Mask: StatMask(record.Uint64(8))}
	if info.Mask&MaskSuperblock != 0 {
		info.DeviceMajor = record.Uint32(16)
		info.DeviceMinor = record.Uint32(20)
		info.SuperblockMagic = record.Uint64(24)
		info.SuperblockFlags = record.Uint32(32)
	}
	if info.Mask&MaskMount != 0 {
		info.ID = ID(record.Uint64(40))
		info.ParentID = ID(record.Uint64(48))
		info.LegacyID = record.Uint32(56)
		info.LegacyParentID = record.Uint32(60)
		info.Attributes = record.Uint64(64)
		info.Propagation = Propagation(record.Uint64(72))
		info.PeerGroup = record.Uint64(80)
		info.MasterGroup = record.Uint64(88)
	}
	if info.Mask&MaskPropagateFrom != 0 {
		info.PropagateFrom = record.Uint64(96)
	}
	if info.Mask&MaskNamespaceID != 0 {
		info.NamespaceID = NamespaceID(record.Uint64(112))
	}
	if info.Mask&MaskSupported != 0 {
		info.Supported = StatMask(record.Uint64(144))
	}

	if err := decodeInfoText(&info, record); err != nil {
		return Info{}, err
	}
	return info, nil
}

func decodeInfoText(info *Info, record mountinfo.Record) error {
	for _, field := range []struct {
		destination *string
		mask        StatMask
		offset      int
	}{
		{&info.MountOptions, MaskMountOptions, 4},
		{&info.FilesystemType, MaskFilesystemType, 36},
		{&info.Root, MaskRoot, 104},
		{&info.MountPoint, MaskMountPoint, 108},
		{&info.FilesystemSubtype, MaskFilesystemSubtype, 120},
		{&info.Source, MaskSource, 124},
	} {
		if info.Mask&field.mask == 0 {
			continue
		}

		value, err := record.String(field.offset)
		if err != nil {
			return err
		}

		*field.destination = value
	}

	for _, field := range []struct {
		destination *([]string)
		mask        StatMask
		offset      int
		count       int
	}{
		{&info.FilesystemOptions, MaskFilesystemOptions, 132, 128},
		{&info.SecurityOptions, MaskSecurityOptions, 140, 136},
		{&info.UIDMappings, MaskUIDMappings, 156, 152},
		{&info.GIDMappings, MaskGIDMappings, 164, 160},
	} {
		if info.Mask&field.mask == 0 {
			continue
		}

		values, err := record.Strings(field.offset, field.count)
		if err != nil {
			return err
		}

		*field.destination = values
	}

	return nil
}
