package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestUnquoteZsh(t *testing.T) {
	cases := map[string]string{
		`$'/home/u/dotfiles'`: "/home/u/dotfiles",
		`$'/tmp/it\'s'`:       "/tmp/it's",
		`$'/tmp/a\\b'`:        `/tmp/a\b`,
		`$'/tmp/caf\303\251'`: "/tmp/café",
		`$'/tmp/x\x41é'`:      "/tmp/xAé",
		`'/tmp/plain'`:        "/tmp/plain",
		`/tmp/bare`:           "/tmp/bare",
		`$'/tmp/tab\there'`:   "/tmp/tab\there",
	}
	for in, want := range cases {
		if got, _ := unquoteZsh(in); got != want {
			t.Errorf("unquoteZsh(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestHistory(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "dirs")
	t.Setenv("J_IMPORT", filepath.Join(dir, "none"))
	for _, d := range []string{"/a", "/b", "/a", "/c", "/b"} {
		if err := add(file, d); err != nil {
			t.Fatal(err)
		}
	}
	dirs, lines, size, err := readHistory(file)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"/b", "/c", "/a"}; !reflect.DeepEqual(dirs, want) || lines != 5 {
		t.Fatalf("readHistory = %v %d, want %v 5", dirs, lines, want)
	}
	// A line appended after the read survives the rewrite.
	add(file, "/d")
	if err := rewrite(file, dirs, size); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(file)
	if got, want := string(data), "/a\n/c\n/b\n/d\n"; got != want {
		t.Fatalf("after rewrite %q, want %q", got, want)
	}
}

func TestImport(t *testing.T) {
	dir := t.TempDir()
	cdr := filepath.Join(dir, "cdr")
	os.WriteFile(cdr, []byte("$'/new'\n$'/mid'\n$'/old'\n"), 0o600)
	t.Setenv("J_IMPORT", cdr)
	file := filepath.Join(dir, "j/dirs")
	var got []string
	for d := range recentUnchecked(file) {
		got = append(got, d)
	}
	waitCompaction()
	if want := []string{"/new", "/mid", "/old"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("import = %v, want %v", got, want)
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "/old\n/mid\n/new\n" {
		t.Fatalf("imported file %q %v", data, err)
	}
}

func TestCompaction(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "dirs")
	t.Setenv("J_IMPORT", filepath.Join(dir, "none"))
	t.Setenv("J_MAX", "3")
	var b strings.Builder
	for i := 0; i < 200; i++ {
		b.WriteString("/x" + string(rune('a'+i%5)) + "\n")
	}
	os.WriteFile(file, []byte(b.String()), 0o600)
	for range recentUnchecked(file) {
	}
	waitCompaction()
	data, _ := os.ReadFile(file)
	if got, want := string(data), "/xc\n/xd\n/xe\n"; got != want {
		t.Fatalf("compacted %q, want %q", got, want)
	}
}

func TestExisting(t *testing.T) {
	dir := t.TempDir()
	os.Mkdir(filepath.Join(dir, "a"), 0o700)
	os.Mkdir(filepath.Join(dir, "c"), 0o700)
	os.WriteFile(filepath.Join(dir, "f"), nil, 0o600)
	in := []string{filepath.Join(dir, "c"), filepath.Join(dir, "gone"), filepath.Join(dir, "f"), filepath.Join(dir, "a")}
	var got []string
	existing(in, time.Second, func(d string) { got = append(got, d) })
	if want := []string{in[0], in[3]}; !reflect.DeepEqual(got, want) {
		t.Fatalf("existing = %v, want %v", got, want)
	}
}

func TestPurge(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "dirs")
	t.Setenv("J_IMPORT", filepath.Join(dir, "none"))
	keep := filepath.Join(dir, "keep")
	os.Mkdir(keep, 0o700)
	add(file, keep)
	add(file, filepath.Join(dir, "gone"))
	add(file, filepath.Join(dir, "gone/sub"))
	if err := purge(file); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(file)
	if got := string(data); got != keep+"\n" {
		t.Fatalf("after purge %q", got)
	}
}

func TestSplitWords(t *testing.T) {
	got, err := splitWords(`--height 20 --prompt 'jump> ' --border="rounded"`)
	want := []string{"--height", "20", "--prompt", "jump> ", "--border=rounded"}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("splitWords = %q %v", got, err)
	}
}

func TestInitImports(t *testing.T) {
	dir := t.TempDir()
	cdr := filepath.Join(dir, "cdr")
	os.WriteFile(cdr, []byte("$'/new'\n$'/old'\n"), 0o600)
	t.Setenv("J_IMPORT", cdr)
	t.Setenv("J_DATA", filepath.Join(dir, "j/dirs"))
	stdout := os.Stdout
	os.Stdout, _ = os.Open(os.DevNull)
	_, err := run([]string{"init", "zsh"})
	os.Stdout = stdout
	data, _ := os.ReadFile(filepath.Join(dir, "j/dirs"))
	if err != nil || string(data) != "/old\n/new\n" {
		t.Fatalf("init import %q %v", data, err)
	}
}
