package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"testing"
)

// peFixture 造一个最小 PE：DOS 头 + PE 签名 + COFF 头（AMD64、无节）+ PE32+ 可选头。
// 只有 OptionalHeader64.Subsystem（可选头偏移 68）是被测字段，其余填 0。
func peFixture(subsystem uint16) []byte {
	const (
		dosLen   = 64
		coffLen  = 20
		optLen   = 240 // binary.Size(pe.OptionalHeader64{})
		optStart = dosLen + 4 + coffLen
	)
	b := make([]byte, optStart+optLen)
	b[0], b[1] = 'M', 'Z'
	binary.LittleEndian.PutUint32(b[0x3c:], dosLen) // e_lfanew
	copy(b[dosLen:], "PE\x00\x00")
	coff := b[dosLen+4:]
	binary.LittleEndian.PutUint16(coff[0:], 0x8664)  // Machine = AMD64
	binary.LittleEndian.PutUint16(coff[16:], optLen) // SizeOfOptionalHeader
	opt := b[optStart:]
	binary.LittleEndian.PutUint16(opt[0:], 0x20b) // Magic = PE32+
	binary.LittleEndian.PutUint16(opt[68:], subsystem)
	binary.LittleEndian.PutUint32(opt[108:], 16) // NumberOfRvaAndSizes（须与数据目录大小一致）
	return b
}

// TestPEFixtureParses：fixture 本身必须能被标准库解析，否则下面的断言都在测空气。
func TestPEFixtureParses(t *testing.T) {
	f, err := pe.NewFile(bytes.NewReader(peFixture(2)))
	if err != nil {
		t.Fatalf("pe.NewFile: %v", err)
	}
	oh, ok := f.OptionalHeader.(*pe.OptionalHeader64)
	if !ok {
		t.Fatalf("optional header = %T", f.OptionalHeader)
	}
	if oh.Subsystem != 2 {
		t.Fatalf("subsystem = %d, want 2", oh.Subsystem)
	}
}

// TestIsGUISubsystem：桌面版（GUI 子系统）进界面，命令行版（console 子系统）不进；
// 非 PE 输入（脚本 / ELF / Mach-O）不能误判。
func TestIsGUISubsystem(t *testing.T) {
	if !isGUISubsystem(bytes.NewReader(peFixture(2))) {
		t.Fatal("GUI subsystem must be detected as the desktop app")
	}
	if isGUISubsystem(bytes.NewReader(peFixture(3))) {
		t.Fatal("console subsystem is the CLI build, not the desktop app")
	}
	if isGUISubsystem(bytes.NewReader([]byte("#!/bin/sh\necho hi\n"))) {
		t.Fatal("non-PE input must not be detected as a GUI app")
	}
	if isGUISubsystem(bytes.NewReader(nil)) {
		t.Fatal("empty input must not be detected as a GUI app")
	}
}
