package main

import (
	"bytes"
	"errors"
	"flag"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseFlagsDefaults(t *testing.T) {
	o, err := parseFlags(nil, "/home/u", &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	want := options{
		roots:    []string{filepath.Join("/home/u", "src")},
		cacheDir: filepath.Join("/home/u", ".cache", "azdo-tui"),
		claude:   "claude",
		refresh:  time.Minute,
	}
	if !reflect.DeepEqual(o, want) {
		t.Fatalf("got %+v, want %+v", o, want)
	}
}

func TestParseFlagsOverrides(t *testing.T) {
	args := []string{"-org", "https://dev.azure.com/o", "-project", "P", "-repos-root", "/a, /b,,", "-cache-dir", "/c", "-claude", "/bin/cl", "-refresh", "0"}
	o, err := parseFlags(args, "/home/u", &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	want := options{org: "https://dev.azure.com/o", project: "P", roots: []string{"/a", "/b"}, cacheDir: "/c", claude: "/bin/cl"}
	if !reflect.DeepEqual(o, want) {
		t.Fatalf("got %+v, want %+v", o, want)
	}
}

func TestParseFlagsErrors(t *testing.T) {
	var out bytes.Buffer
	if _, err := parseFlags([]string{"-nope"}, "/h", &out); err == nil || !strings.Contains(out.String(), "nope") {
		t.Fatalf("unknown flag: err=%v out=%q", err, out.String())
	}
	if _, err := parseFlags([]string{"stray"}, "/h", &out); err == nil || !strings.Contains(err.Error(), "stray") {
		t.Fatalf("stray arg: %v", err)
	}
	if _, err := parseFlags([]string{"-h"}, "/h", &out); !errors.Is(err, flag.ErrHelp) {
		t.Fatalf("-h should return flag.ErrHelp, got %v", err)
	}
}

func TestBuildModel(t *testing.T) {
	if m := buildModel(options{roots: []string{"/x"}, cacheDir: "/c", claude: "claude"}); m == nil {
		t.Fatal("nil model")
	}
}
