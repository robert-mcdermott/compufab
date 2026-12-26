package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestFilesAreCurrent(t *testing.T) {
	files, err := build("../..")
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		if got, err := os.ReadFile(filepath.Join("../..", name)); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s is out of date (%v). Run: go run ./internal/apidoc", name, err)
		}
	}
}

func TestSameEveryTime(t *testing.T) {
	first, err := build("../..")
	if err != nil {
		t.Fatal(err)
	}
	for range 5 {
		again, err := build("../..")
		if err != nil {
			t.Fatal(err)
		}
		for name := range first {
			if !bytes.Equal(first[name], again[name]) {
				t.Fatalf("%s is different every time", name)
			}
		}
	}
}
