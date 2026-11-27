package pty

import (
	"bytes"
	"testing"
)

func TestRingBufferBasicAndWrap(t *testing.T) {
	rb := NewRingBuffer(10)

	off := rb.Write([]byte("hello "))
	if off != 6 {
		t.Fatalf("expected offset 6, got %d", off)
	}
	off = rb.Write([]byte("world!")) // total 12 bytes -> base=2, end=12 ("llo world!")
	if off != 12 {
		t.Fatalf("expected offset 12, got %d", off)
	}

	data, trunc, next := rb.ReadFrom(0)
	if !trunc || next != 12 || string(data) != "llo world!" {
		t.Fatalf("unexpected ReadFrom(0): data=%q trunc=%v next=%d", data, trunc, next)
	}

	data, trunc, next = rb.ReadFrom(6)
	if trunc || next != 12 || string(data) != "world!" {
		t.Fatalf("unexpected ReadFrom(6): data=%q trunc=%v next=%d", data, trunc, next)
	}

	data, trunc, next = rb.ReadFrom(12)
	if trunc || next != 12 || len(data) != 0 {
		t.Fatalf("unexpected ReadFrom(12): len=%d trunc=%v next=%d", len(data), trunc, next)
	}
}

func TestRingBufferOversizedWrite(t *testing.T) {
	rb := NewRingBuffer(8)
	payload := bytes.Repeat([]byte("A"), 20)
	copy(payload[12:], "12345678")
	rb.Write(payload)

	data, trunc, next := rb.ReadFrom(0)
	if !trunc || next != 20 || string(data) != "12345678" {
		t.Fatalf("unexpected oversized result: data=%q trunc=%v next=%d", data, trunc, next)
	}
}
