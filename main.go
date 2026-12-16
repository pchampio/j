// j: jump to a recent directory with an embedded fzf.
//
// The shell records each directory it enters by appending one line to the
// history file (no process starts). j reads the file once, keeps the newest
// occurrence of each directory, checks in parallel that the directories exist,
// and streams them into fzf in recency order while it checks the rest.
package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/charlievieth/fastwalk"
	fzf "github.com/junegunn/fzf/src"
)

var version = "dev"

const usage = `usage: j [<query>]        jump to a recent directory
       j .. [<query>]     jump to a parent directory
       j . [<query>]      jump to a subdirectory
       j --purge          remove the directories that do not exist from the history
       j add <dir>        add a directory to the history
       j init zsh         print the zsh integration (eval "$(j init zsh)")
       j --version

The selected directory goes to stdout: the shell function from "j init zsh" changes to it.

Environment:
  J_DATA      the history file (default: ${XDG_DATA_HOME:-~/.local/share}/j/dirs)
  J_MAX       the number of directories to keep (default: 10000)
  J_IMPORT    a zsh cdr file to import when the history file does not exist
              (default: ~/.chpwd-recent-dirs)
  J_FZF_OPTS  more fzf options (FZF_DEFAULT_OPTS applies too)
`

func main() {
	code, err := run(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "j:", err)
		if code == 0 {
			code = 2
		}
	}
	os.Exit(code)
}

func run(args []string) (int, error) {
	cmd := ""
	if len(args) > 0 {
		cmd = args[0]
	}
	switch cmd {
	case "-h", "--help":
		fmt.Print(usage)
		return 0, nil
	case "-v", "--version":
		fmt.Println(version)
		return 0, nil
	case "-p", "--purge":
		return 0, purge(historyFile())
	case "add":
		if len(args) != 2 {
			return 2, errors.New("usage: j add <dir>")
		}
		return 0, add(historyFile(), args[1])
	case "init":
		if len(args) != 2 || args[1] != "zsh" {
			return 2, errors.New("usage: j init zsh")
		}
		// Import the zsh cdr history now: the chpwd hook creates the file
		// at the first cd, before any j.
		if file := historyFile(); !fileExists(file) {
			if data, _ := importCdr(file); len(data) > 0 {
				if err := os.MkdirAll(filepath.Dir(file), 0o700); err == nil {
					os.WriteFile(file, data, 0o600)
				}
			}
		}
		fmt.Print(zshInit)
		return 0, nil
	case "..":
		return pick(parents(), strings.Join(args[1:], " "), "--no-sort")
	case ".":
		return pick(subdirs("."), strings.Join(args[1:], " "))
	case "--":
		args = args[1:]
	}
	return pick(recent(historyFile()), strings.Join(args, " "))
}

func historyFile() string {
	if f := os.Getenv("J_DATA"); f != "" {
		return f
	}
	data := os.Getenv("XDG_DATA_HOME")
	if data == "" {
		data = filepath.Join(os.Getenv("HOME"), ".local/share")
	}
	return filepath.Join(data, "j/dirs")
}

func maxEntries() int {
	if n, err := strconv.Atoi(os.Getenv("J_MAX")); err == nil && n > 0 {
		return n
	}
	return 10000
}

// pick runs fzf on the items of the channel and prints the selection.
func pick(items <-chan string, query string, extra ...string) (int, error) {
	args := []string{"--height", "10", "--reverse", "-i", "--select-1", "--scheme=path"}
	args = append(args, extra...)
	if more := os.Getenv("J_FZF_OPTS"); more != "" {
		words, err := splitWords(more)
		if err != nil {
			return 2, fmt.Errorf("J_FZF_OPTS: %w", err)
		}
		args = append(args, words...)
	}
	args = append(args, "--query", query)
	opts, err := fzf.ParseOptions(true, args)
	if err != nil {
		return fzf.ExitError, err
	}
	input := make(chan string, 256)
	output := make(chan string)
	opts.Input, opts.Output = input, output
	go func() {
		for item := range items {
			input <- item
		}
		close(input)
	}()
	var selected []string
	done := make(chan struct{})
	go func() {
		for s := range output {
			selected = append(selected, s)
		}
		close(done)
	}()
	code, err := fzf.Run(opts)
	close(output)
	<-done
	for _, s := range selected {
		fmt.Println(s)
	}
	waitCompaction()
	return code, err
}

// splitWords splits shell-like words: spaces separate, quotes group.
func splitWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	in, quote := false, rune(0)
	for _, r := range s {
		switch {
		case quote != 0 && r == quote:
			quote = 0
		case quote != 0:
			cur.WriteRune(r)
		case r == '\'' || r == '"':
			quote, in = r, true
		case r == ' ' || r == '\t' || r == '\n':
			if in {
				words = append(words, cur.String())
				cur.Reset()
				in = false
			}
		default:
			cur.WriteRune(r)
			in = true
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote")
	}
	if in {
		words = append(words, cur.String())
	}
	return words, nil
}

// --- history -----------------------------------------------------------------

// readHistory returns the directories newest first (one each), the raw line
// count and the file size it read.
func readHistory(file string) (dirs []string, lines int, size int64, err error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		data, err = importCdr(file)
	}
	if err != nil {
		return nil, 0, 0, err
	}
	size = int64(len(data))
	seen := make(map[string]struct{}, 1024)
	end := len(data)
	for end > 0 {
		start := bytes.LastIndexByte(data[:end], '\n') + 1
		line := string(data[start:end])
		if start > 0 {
			end = start - 1
		} else {
			end = 0
		}
		if line == "" {
			continue
		}
		lines++
		if _, ok := seen[line]; ok {
			continue
		}
		seen[line] = struct{}{}
		dirs = append(dirs, line)
	}
	return dirs, lines, size, nil
}

func add(file, dir string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if strings.ContainsRune(abs, '\n') {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(abs + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

var compaction sync.WaitGroup

func waitCompaction() { compaction.Wait() }

// rewrite replaces the file with dirs (given newest first, written oldest
// first). Lines that the shell appended after the read (past size) stay.
func rewrite(file string, dirs []string, size int64) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(file), ".dirs-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	w := bufio.NewWriterSize(tmp, 1<<16)
	for i := len(dirs) - 1; i >= 0; i-- {
		w.WriteString(dirs[i])
		w.WriteByte('\n')
	}
	if f, err := os.Open(file); err == nil {
		if _, err := f.Seek(size, 0); err == nil {
			w.ReadFrom(f)
		}
		f.Close()
	}
	if err := w.Flush(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), file)
}

// recent streams the history directories that exist, newest first.
func recent(file string) <-chan string { return history(file, true) }

// recentUnchecked streams the history without the existence check (tests).
func recentUnchecked(file string) <-chan string { return history(file, false) }

func history(file string, check bool) <-chan string {
	out := make(chan string, 256)
	dirs, lines, size, err := readHistory(file)
	if err != nil {
		fmt.Fprintln(os.Stderr, "j:", err)
		close(out)
		return out
	}
	// Compact the file when duplicates pile up or it holds too many.
	max := maxEntries()
	if lines > len(dirs)+64+len(dirs)/4 || len(dirs) > max || (lines > 0 && !fileExists(file)) {
		keep := dirs
		if len(keep) > max {
			keep = keep[:max]
		}
		compaction.Add(1)
		go func() {
			defer compaction.Done()
			if err := rewrite(file, keep, size); err != nil {
				fmt.Fprintln(os.Stderr, "j:", err)
			}
		}()
	}
	go func() {
		defer close(out)
		if !check {
			for _, d := range dirs {
				out <- d
			}
			return
		}
		existing(dirs, 300*time.Millisecond, func(d string) { out <- d })
	}()
	return out
}

func fileExists(file string) bool {
	_, err := os.Stat(file)
	return err == nil
}

// existing emits dirs in order, without those that are not directories, each
// as soon as it and the ones before it are checked. Workers stat in parallel.
// After the timeout (a hung network mount), the directories not checked yet
// are emitted without a check.
func existing(dirs []string, timeout time.Duration, emit func(string)) {
	type result struct {
		done chan struct{}
		ok   bool
	}
	results := make([]result, len(dirs))
	for i := range results {
		results[i].done = make(chan struct{})
	}
	jobs := make(chan int, len(dirs))
	for i := range dirs {
		jobs <- i
	}
	close(jobs)
	workers := 32
	if len(dirs) < workers {
		workers = len(dirs)
	}
	for w := 0; w < workers; w++ {
		go func() {
			for i := range jobs {
				st, err := os.Stat(dirs[i])
				results[i].ok = err == nil && st.IsDir()
				close(results[i].done)
			}
		}()
	}
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	expired := false
	for i := range dirs {
		if !expired {
			select {
			case <-results[i].done:
				if results[i].ok {
					emit(dirs[i])
				}
				continue
			case <-deadline.C:
				expired = true
			}
		}
		select {
		case <-results[i].done:
			if results[i].ok {
				emit(dirs[i])
			}
		default:
			emit(dirs[i])
		}
	}
}

// purge removes the directories that do not exist. A directory that cannot
// be checked in time (a hung mount) or for another reason stays.
func purge(file string) error {
	dirs, _, size, err := readHistory(file)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	gone := map[string]bool{}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 32)
	for _, d := range dirs {
		wg.Add(1)
		go func(d string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			st, err := os.Stat(d)
			if (err == nil && !st.IsDir()) || errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
				mu.Lock()
				gone[d] = true
				mu.Unlock()
			}
		}(d)
	}
	finished := make(chan struct{})
	go func() { wg.Wait(); close(finished) }()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		fmt.Fprintln(os.Stderr, "j: some directories did not answer in 10 s: they stay")
	}
	mu.Lock()
	defer mu.Unlock()
	keep := dirs[:0:0]
	for _, d := range dirs {
		if gone[d] {
			fmt.Println("remove", d)
		} else {
			keep = append(keep, d)
		}
	}
	return rewrite(file, keep, size)
}

// --- parent and subdirectories --------------------------------------------------

// parents lists the parents of the current directory, nearest first.
func parents() <-chan string {
	out := make(chan string, 64)
	wd, err := os.Getwd()
	if err != nil {
		close(out)
		return out
	}
	go func() {
		defer close(out)
		for d := filepath.Dir(wd); ; d = filepath.Dir(d) {
			out <- d
			if d == "/" || d == filepath.Dir(d) {
				return
			}
		}
	}()
	return out
}

// subdirs walks root in parallel and streams its subdirectories (relative,
// hidden ones too, without .git), as they come.
func subdirs(root string) <-chan string {
	out := make(chan string, 1024)
	go func() {
		defer close(out)
		conf := fastwalk.Config{Follow: false}
		fastwalk.Walk(&conf, root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if !d.IsDir() || path == root {
				return nil
			}
			if d.Name() == ".git" {
				return fastwalk.SkipDir
			}
			out <- strings.TrimPrefix(path, "./")
			return nil
		})
	}()
	return out
}

// --- import of the zsh cdr history ---------------------------------------------

// importCdr reads the zsh cdr file (newest first, one $'...' word per line)
// and returns the content of a j history file (oldest first). It does not
// write it: the first compaction does.
func importCdr(file string) ([]byte, error) {
	src := os.Getenv("J_IMPORT")
	if src == "" {
		src = filepath.Join(os.Getenv("HOME"), ".chpwd-recent-dirs")
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return nil, nil
	}
	var dirs []string
	for _, line := range strings.Split(string(data), "\n") {
		if d, ok := unquoteZsh(line); ok && d != "" && !strings.ContainsRune(d, '\n') {
			dirs = append(dirs, d)
		}
	}
	var b bytes.Buffer
	for i := len(dirs) - 1; i >= 0; i-- {
		b.WriteString(dirs[i])
		b.WriteByte('\n')
	}
	return b.Bytes(), nil
}

// unquoteZsh decodes one zsh word quoted with $'...', '...' or nothing.
func unquoteZsh(s string) (string, bool) {
	s = strings.TrimSpace(s)
	switch {
	case strings.HasPrefix(s, "$'") && strings.HasSuffix(s, "'") && len(s) >= 3:
		return unescapeDollar(s[2 : len(s)-1])
	case strings.HasPrefix(s, "'") && strings.HasSuffix(s, "'") && len(s) >= 2:
		return strings.ReplaceAll(s[1:len(s)-1], `'\''`, "'"), true
	default:
		return s, true
	}
}

func unescapeDollar(s string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 == len(s) {
			b.WriteByte(c)
			continue
		}
		i++
		switch c = s[i]; c {
		case 'a':
			b.WriteByte('\a')
		case 'b':
			b.WriteByte('\b')
		case 'e', 'E':
			b.WriteByte(0x1b)
		case 'f':
			b.WriteByte('\f')
		case 'n':
			b.WriteByte('\n')
		case 'r':
			b.WriteByte('\r')
		case 't':
			b.WriteByte('\t')
		case 'v':
			b.WriteByte('\v')
		case 'x', 'u', 'U':
			n := map[byte]int{'x': 2, 'u': 4, 'U': 8}[c]
			j := i + 1
			for j < len(s) && j < i+1+n && isHex(s[j]) {
				j++
			}
			if j == i+1 {
				b.WriteByte('\\')
				b.WriteByte(c)
				continue
			}
			v, _ := strconv.ParseUint(s[i+1:j], 16, 32)
			if c == 'x' {
				b.WriteByte(byte(v))
			} else {
				b.WriteRune(rune(v))
			}
			i = j - 1
		case '0', '1', '2', '3', '4', '5', '6', '7':
			j := i
			for j < len(s) && j < i+3 && s[j] >= '0' && s[j] <= '7' {
				j++
			}
			v, _ := strconv.ParseUint(s[i:j], 8, 8)
			b.WriteByte(byte(v))
			i = j - 1
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), true
}

func isHex(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
