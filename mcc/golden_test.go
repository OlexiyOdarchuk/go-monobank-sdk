package mcc

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// highestCode is the last code the golden table covers: the relay filter
// accepts codes up to 9999, and 10000 is the first code above its range.
const highestCode = 10000

// TestCategoryMatchesRust compares Category with the table of ranges the Rust
// SDK produces (testdata/rust-categories.txt). The relay/1 filter matches on
// the category names, so the two SDKs must agree on every code; this test is
// what notices when one of them is changed alone.
func TestCategoryMatchesRust(t *testing.T) {
	f, err := os.Open("testdata/rust-categories.txt")
	require.NoError(t, err)
	defer f.Close()

	want, err := parseGoldenTable(f)
	require.NoError(t, err)

	// One line per run of codes that differ in the same way, not one per code:
	// a changed block is hundreds of codes.
	var diffs []string
	for code := Code(0); code <= highestCode; {
		got := code.Category()
		if got == want[code] {
			code++
			continue
		}
		end := code
		for end < highestCode && (end+1).Category() == got && want[end+1] == want[code] {
			end++
		}
		diffs = append(diffs, fmt.Sprintf("MCC %d-%d: Category() is %q, the Rust SDK gives %q", int(code), int(end), got, want[code]))
		code = end + 1
	}
	assert.Empty(t, diffs, "Go and Rust give different categories")
}

// parseGoldenTable reads lines of "start end Category" (blank lines and lines
// starting with # are skipped) and returns the category of every code from 0 to
// highestCode. It is an error if a line is malformed or a code is missing or
// listed twice, so a table with a gap or an overlap is never used as the
// reference.
func parseGoldenTable(r io.Reader) ([]Category, error) {
	table := make([]Category, highestCode+1)
	listed := make([]int, highestCode+1)
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 3 {
			return nil, fmt.Errorf("line %d: want \"start end Category\", got %q", n, line)
		}
		from, err := strconv.Atoi(fields[0])
		if err != nil {
			return nil, fmt.Errorf("line %d: start: %w", n, err)
		}
		to, err := strconv.Atoi(fields[1])
		if err != nil {
			return nil, fmt.Errorf("line %d: end: %w", n, err)
		}
		if from < 0 || from > to || to > highestCode {
			return nil, fmt.Errorf("line %d: range %d-%d is reversed or outside 0-%d", n, from, to, highestCode)
		}
		for c := from; c <= to; c++ {
			table[c] = Category(fields[2])
			listed[c]++
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	for c, k := range listed {
		if k != 1 {
			return nil, fmt.Errorf("code %d is listed %d times, want exactly once", c, k)
		}
	}
	return table, nil
}

// TestParseGoldenTable pins the checks of the reader itself: if it accepted
// a table with a gap or an overlap, TestCategoryMatchesRust would compare
// against a reference with holes.
func TestParseGoldenTable(t *testing.T) {
	tests := []struct {
		name    string
		content string
		wantErr string
	}{
		{"whole range", "# comment\n\n0 4999 Unknown\n5000 10000 Retail\n", ""},
		{"single codes", "0 0 Unknown\n1 10000 Retail\n", ""},
		{"gap", "0 4999 Unknown\n5001 10000 Unknown\n", "code 5000 is listed 0 times"},
		{"overlap", "0 5000 Unknown\n5000 10000 Unknown\n", "code 5000 is listed 2 times"},
		{"stops early", "0 9999 Unknown\n", "code 10000 is listed 0 times"},
		{"above the last code", "0 10001 Unknown\n", "reversed or outside"},
		{"reversed", "0 10000 Unknown\n7 3 Retail\n", "reversed or outside"},
		{"missing category", "0 10000\n", "want \"start end Category\""},
		{"not a number", "a 10000 Unknown\n", "start"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			table, err := parseGoldenTable(strings.NewReader(tt.content))
			if tt.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Len(t, table, highestCode+1)
		})
	}
}
