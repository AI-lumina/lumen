//go:build windows

package agentcfg

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// junction 把 link 变成指向 target 的 junction：给一个空目录打 mount point
// reparse point。失败时 link 处不留东西。移植自 magpie
// internal/appdir/link_windows.go（MIT）。
func junction(target, link string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if v := filepath.VolumeName(abs); len(v) != 2 || v[1] != ':' {
		return errNotLocalVolume
	}
	if err := os.Mkdir(link, 0o755); err != nil {
		return err
	}
	if err := setMountPoint(link, abs); err != nil {
		os.Remove(link)
		return err
	}
	return nil
}

// setMountPoint 打开空目录句柄并写入 mount point reparse point。
//
// REPARSE_DATA_BUFFER 的字段布局与 magpie 原实现逐字段一致（计划骨架把四个
// USHORT 字段放在偏移 16-23，错了 8 字节，已按原实现修正）：
//
//	buf[0:4]   ReparseTag = IO_REPARSE_TAG_MOUNT_POINT
//	buf[4:6]   ReparseDataLength（回填 = len(data)，data 是 8 字节头之后的全部）
//	buf[6:8]   Reserved = 0
//	buf[8:10]  SubstituteNameOffset = 0（相对 PathBuffer，即 buf[16:]）
//	buf[10:12] SubstituteNameLength = 2*len(sub)，不含 NUL
//	buf[12:14] PrintNameOffset = 2*(len(sub)+1)，即跳过 sub 与它的 NUL
//	buf[14:16] PrintNameLength = 2*len(shown)，不含 NUL
//	buf[16:..] 两个 UTF-16 串，各以 NUL 结尾
func setMountPoint(link, target string) error {
	p, err := windows.UTF16PtrFromString(link)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	sub := utf16.Encode([]rune(`\??\` + target))
	shown := utf16.Encode([]rune(target))
	// 两个名字都以 NUL 结尾
	path := make([]uint16, 0, len(sub)+len(shown)+2)
	path = append(append(append(append(path, sub...), 0), shown...), 0)
	data := make([]byte, 8+2*len(path))
	binary.LittleEndian.PutUint16(data[0:], 0)                      // SubstituteNameOffset
	binary.LittleEndian.PutUint16(data[2:], uint16(2*len(sub)))     // SubstituteNameLength
	binary.LittleEndian.PutUint16(data[4:], uint16(2*(len(sub)+1))) // PrintNameOffset
	binary.LittleEndian.PutUint16(data[6:], uint16(2*len(shown)))   // PrintNameLength
	for i, c := range path {
		binary.LittleEndian.PutUint16(data[8+2*i:], c)
	}
	buf := make([]byte, 8+len(data))
	binary.LittleEndian.PutUint32(buf[0:], windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(buf[4:], uint16(len(data))) // ReparseDataLength
	copy(buf[8:], data)
	var n uint32
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT,
		&buf[0], uint32(len(buf)), nil, 0, &n, nil)
}
