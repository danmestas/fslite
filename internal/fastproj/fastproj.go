// Package fastproj implements pure-Go FAST (Fossilized AST) lossless
// declaration projection, wire-compatible with libfast (`fast-meta-v1`).
//
// A FAST file directory stores a source file `<path>` as `<path>/_meta` plus
// declaration leaf files `<path>/<order>_<kind>_<label>`. Join reconstructs
// the original byte stream and verifies SHA3-256 digests; Split and Resplit
// project flat source files back into FAST leaves using LCS-aligned fractional
// ordering keys so untouched sibling leaves preserve their paths and hashes.
package fastproj

import (
	"bytes"
	"crypto/sha3"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

const (
	// MetaVersion is the canonical format header for FAST _meta manifests.
	MetaVersion = "fast-meta-v1"
	// MetaFile is the manifest filename inside every FAST file directory.
	MetaFile = "_meta"
	// SHA3HexLen is the lowercase hex length of a SHA3-256 digest.
	SHA3HexLen = 64
)

var (
	// ErrInvalid indicates a malformed FAST manifest or invalid arguments.
	ErrInvalid = errors.New("fastproj: invalid FAST format or arguments")
	// ErrHashMismatch indicates a leaf or reconstructed file failed SHA3-256 verification.
	ErrHashMismatch = errors.New("fastproj: SHA3-256 hash mismatch")
	// ErrPathTraversal indicates an unsafe leaf name (traversal, separator, or .ro).
	ErrPathTraversal = errors.New("fastproj: path traversal rejected")
	// ErrNotFound indicates a leaf referenced by _meta is missing.
	ErrNotFound = errors.New("fastproj: missing FAST leaf")
)

// Lang identifies the source language used by the declaration splitter.
type Lang int

const (
	LangRaw Lang = iota
	LangC
	LangZig
	LangGo
	LangRust
	LangJS
	LangJava
	LangPython
	LangRuby
	LangErlang
	LangElixir
)

// String returns the canonical `_meta` `L` card language identifier.
func (l Lang) String() string {
	switch l {
	case LangC:
		return "c"
	case LangZig:
		return "zig"
	case LangGo:
		return "go"
	case LangRust:
		return "rust"
	case LangJS:
		return "js"
	case LangJava:
		return "java"
	case LangPython:
		return "python"
	case LangRuby:
		return "ruby"
	case LangErlang:
		return "erlang"
	case LangElixir:
		return "elixir"
	default:
		return "raw"
	}
}

// ParseLang parses a `_meta` `L` card language identifier.
func ParseLang(name string) Lang {
	switch name {
	case "c":
		return LangC
	case "zig":
		return LangZig
	case "go":
		return LangGo
	case "rust":
		return LangRust
	case "js":
		return LangJS
	case "java":
		return LangJava
	case "python":
		return LangPython
	case "ruby":
		return LangRuby
	case "erlang":
		return LangErlang
	case "elixir":
		return LangElixir
	default:
		return LangRaw
	}
}

func langFromExt(name string) Lang {
	dot := strings.LastIndexByte(name, '.')
	if dot < 0 {
		return LangRaw
	}
	switch name[dot:] {
	case ".c", ".h", ".cc", ".hh", ".cpp", ".cxx", ".hpp", ".hxx":
		return LangC
	case ".zig":
		return LangZig
	case ".go":
		return LangGo
	case ".rs":
		return LangRust
	case ".js", ".mjs", ".cjs", ".ts", ".tsx", ".jsx":
		return LangJS
	case ".java":
		return LangJava
	case ".py", ".pyi":
		return LangPython
	case ".rb":
		return LangRuby
	case ".erl", ".hrl":
		return LangErlang
	case ".ex", ".exs":
		return LangElixir
	default:
		return LangRaw
	}
}

// DetectLang infers the source language from a file path or FAST leaf path
// (such as `foo/bar.zig/00010_fn_baz`).
func DetectLang(relPath string) Lang {
	p := strings.TrimRight(relPath, "/")
	if p == "" {
		return LangRaw
	}
	slash := strings.LastIndexByte(p, '/')
	base := p
	if slash >= 0 {
		base = p[slash+1:]
	}
	if lang := langFromExt(base); lang != LangRaw {
		return lang
	}
	if slash > 0 {
		parent := p[:slash]
		prevSlash := strings.LastIndexByte(parent, '/')
		pbase := parent
		if prevSlash >= 0 {
			pbase = parent[prevSlash+1:]
		}
		return langFromExt(pbase)
	}
	return LangRaw
}

// SHA3Hex returns the lowercase 64-character FIPS 202 SHA3-256 hex digest.
func SHA3Hex(data []byte) string {
	sum := sha3.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// IsHeaderRO reports whether a path or filename is a read-only `.ro` closure
// artifact (such as `<file>.__header__.ro`).
func IsHeaderRO(name string) bool {
	return strings.HasSuffix(name, ".ro")
}

// ValidLeafName reports whether name is safe and valid as a FAST leaf filename.
// It rejects empty names, names over 200 bytes, leading dots, `_meta`, `*.ro`,
// path separators, and control characters.
func ValidLeafName(name string) bool {
	if len(name) == 0 || len(name) > 200 {
		return false
	}
	if name[0] == '.' || name == MetaFile || IsHeaderRO(name) {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c == '/' || c == '\\' || c < 0x20 || c == 0x7f {
			return false
		}
	}
	return true
}

// HasMetaHeader reports whether data starts with a `fast-meta-v1` version card.
func HasMetaHeader(data []byte) bool {
	const prefix = "V " + MetaVersion
	if !bytes.HasPrefix(data, []byte(prefix)) {
		return false
	}
	if len(data) == len(prefix) {
		return true
	}
	return data[len(prefix)] == '\n' || data[len(prefix)] == '\r'
}

// PrevKey carries a prior leaf's ordering key and identity for LCS re-splitting.
type PrevKey struct {
	Order string
	Kind  string
	Label string
}

// Leaf represents one declaration leaf produced by Split or Resplit.
type Leaf struct {
	Name    string
	Order   string
	Kind    string
	Label   string
	Data    []byte
	SHA3Hex string
}

// SplitResult holds the FAST leaves and `_meta` manifest for one source file.
type SplitResult struct {
	Leaves      []Leaf
	MetaData    []byte
	OrigSHA3Hex string
	OrigLen     int
	Lang        Lang
}

// SegKind distinguishes inline trivia from leaf references inside `_meta`.
type SegKind int

const (
	SegTrivia SegKind = iota
	SegLeaf
)

// MetaSeg is a single ordered reconstruction segment in `_meta`.
type MetaSeg struct {
	Kind     SegKind
	Trivia   []byte
	LeafName string
	LeafLen  int
	LeafSHA3 string
}

// Meta is a parsed `fast-meta-v1` reconstruction manifest.
type Meta struct {
	Lang        Lang
	OrigSHA3Hex string
	OrigLen     int
	Mode        uint32
	Segs        []MetaSeg
}

// LeafNames returns the leaf filenames referenced by m in manifest order.
func (m *Meta) LeafNames() []string {
	var out []string
	for _, seg := range m.Segs {
		if seg.Kind == SegLeaf {
			out = append(out, seg.LeafName)
		}
	}
	return out
}

// ParseLeafNameParts splits `<order>_<kind>_<label>` into its three parts.
func ParseLeafNameParts(name string) (order, kind, label string, ok bool) {
	if len(name) < 9 {
		return "", "", "", false
	}
	for i := 0; i < 5; i++ {
		if !isASCIIDigit(name[i]) {
			return "", "", "", false
		}
	}
	p := 5
	for p+2 < len(name) && name[p] == '_' && isASCIIDigit(name[p+1]) && name[p+2] == '_' {
		p += 2
	}
	if p >= len(name) || name[p] != '_' {
		return "", "", "", false
	}
	rest := name[p+1:]
	sep := strings.IndexByte(rest, '_')
	if sep <= 0 || sep+1 >= len(rest) {
		return "", "", "", false
	}
	return name[:p], rest[:sep], rest[sep+1:], true
}

// PrevKeysFromMeta extracts prior leaf ordering keys from a parsed `_meta`.
func PrevKeysFromMeta(m *Meta) []PrevKey {
	if m == nil {
		return nil
	}
	keys := make([]PrevKey, 0, len(m.Segs))
	for _, seg := range m.Segs {
		if seg.Kind != SegLeaf {
			continue
		}
		ord, knd, lbl, ok := ParseLeafNameParts(seg.LeafName)
		if ok {
			keys = append(keys, PrevKey{Order: ord, Kind: knd, Label: lbl})
		}
	}
	return keys
}

// ParseMeta parses a `fast-meta-v1` `_meta` manifest.
func ParseMeta(data []byte) (*Meta, error) {
	m := &Meta{Mode: 0o644}
	seenV, seenH, seenB := false, false, false

	pos := 0
	for pos < len(data) {
		ls := pos
		le := pos
		for le < len(data) && data[le] != '\n' {
			le++
		}
		line := data[ls:le]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		if le < len(data) {
			pos = le + 1
		} else {
			pos = len(data)
		}

		if len(line) == 0 {
			continue
		}
		if len(line) < 2 || line[1] != ' ' {
			return nil, ErrInvalid
		}
		rest := string(line[2:])
		switch line[0] {
		case 'V':
			if rest != MetaVersion {
				return nil, ErrInvalid
			}
			seenV = true
		case 'L':
			m.Lang = ParseLang(rest)
		case 'H':
			if len(rest) != SHA3HexLen || !isValidHex(rest) {
				return nil, ErrInvalid
			}
			m.OrigSHA3Hex = rest
			seenH = true
		case 'B':
			v, ok := parseUint(rest)
			if !ok {
				return nil, ErrInvalid
			}
			m.OrigLen = int(v)
			seenB = true
		case 'M':
			if len(rest) == 0 || len(rest) > 6 {
				return nil, ErrInvalid
			}
			var mode uint32
			for i := 0; i < len(rest); i++ {
				if rest[i] < '0' || rest[i] > '7' {
					return nil, ErrInvalid
				}
				mode = (mode << 3) | uint32(rest[i]-'0')
			}
			if mode&0o777 != 0 {
				m.Mode = mode & 0o777
			} else {
				m.Mode = 0o644
			}
		case 'T':
			sp := strings.IndexByte(rest, ' ')
			if sp < 0 {
				tlen, ok := parseUint(rest)
				if !ok || tlen != 0 {
					return nil, ErrInvalid
				}
				continue
			}
			tlen, ok := parseUint(rest[:sp])
			if !ok {
				return nil, ErrInvalid
			}
			hexStr := rest[sp+1:]
			if uint64(len(hexStr)) != tlen*2 {
				return nil, ErrInvalid
			}
			var trivia []byte
			if tlen > 0 {
				decoded, err := hex.DecodeString(hexStr)
				if err != nil {
					return nil, ErrInvalid
				}
				trivia = decoded
			}
			m.Segs = append(m.Segs, MetaSeg{
				Kind:   SegTrivia,
				Trivia: trivia,
			})
		case 'F':
			sp1 := strings.IndexByte(rest, ' ')
			if sp1 < 0 {
				return nil, ErrInvalid
			}
			after1 := rest[sp1+1:]
			sp2 := strings.IndexByte(after1, ' ')
			if sp2 < 0 {
				return nil, ErrInvalid
			}
			leafName := rest[:sp1]
			lflen, ok := parseUint(after1[:sp2])
			if !ok {
				return nil, ErrInvalid
			}
			hashStr := after1[sp2+1:]
			if len(hashStr) != SHA3HexLen || !isValidHex(hashStr) {
				return nil, ErrInvalid
			}
			if !ValidLeafName(leafName) {
				return nil, ErrPathTraversal
			}
			m.Segs = append(m.Segs, MetaSeg{
				Kind:     SegLeaf,
				LeafName: leafName,
				LeafLen:  int(lflen),
				LeafSHA3: hashStr,
			})
		default:
			return nil, ErrInvalid
		}
	}

	if !seenV || !seenH || !seenB {
		return nil, ErrInvalid
	}
	return m, nil
}

// Join reconstructs the original file bytes from `_meta` and the provided leaf
// map. Any `.ro` entries in leaves are ignored. When verifySHA3 is true, every
// referenced leaf and the final joined byte stream are verified against their
// SHA3-256 digests in `_meta`.
func Join(metaData []byte, leaves map[string][]byte, verifySHA3 bool) ([]byte, *Meta, error) {
	m, err := ParseMeta(metaData)
	if err != nil {
		return nil, nil, err
	}

	out := make([]byte, 0, m.OrigLen)
	for _, seg := range m.Segs {
		if seg.Kind == SegTrivia {
			out = append(out, seg.Trivia...)
			continue
		}
		if IsHeaderRO(seg.LeafName) {
			return nil, nil, ErrPathTraversal
		}
		leafData, ok := leaves[seg.LeafName]
		if !ok {
			return nil, nil, fmt.Errorf("%w: %s", ErrNotFound, seg.LeafName)
		}
		if verifySHA3 {
			if len(leafData) != seg.LeafLen || SHA3Hex(leafData) != seg.LeafSHA3 {
				return nil, nil, fmt.Errorf("%w: leaf %s", ErrHashMismatch, seg.LeafName)
			}
		}
		out = append(out, leafData...)
	}

	if verifySHA3 {
		if len(out) != m.OrigLen || SHA3Hex(out) != m.OrigSHA3Hex {
			return nil, nil, fmt.Errorf("%w: joined file", ErrHashMismatch)
		}
	}
	return out, m, nil
}

// Split losslessly splits src into FAST declaration leaves and a `_meta`
// manifest. If prevKeys is non-empty, LCS-aligned fractional keys preserve
// untouched declarations' ordering keys. mode defaults to 0o644 when 0.
func Split(relPath string, src []byte, mode uint32, prevKeys []PrevKey) (*SplitResult, error) {
	lang := LangRaw
	if relPath != "" {
		lang = DetectLang(relPath)
	}

	var spans []span
	switch {
	case len(src) == 0:
		// Empty file: 0 leaves, 0 trivia.
	case isBinary(src) || lang == LangRaw:
		lang = LangRaw
		spans = pushSpan(spans, 0, len(src), "raw", "file")
	case lang == LangPython:
		spans = splitPython(src)
	case lang == LangRuby || lang == LangElixir:
		spans = splitRubyElixir(src, lang)
	case lang == LangErlang:
		spans = splitErlang(src)
	default:
		spans = splitBraceLang(src, lang)
	}

	// Guarantee non-empty files have at least one leaf (e.g. comments-only files).
	if len(src) > 0 && len(spans) == 0 {
		spans = pushSpan(spans, 0, len(src), "raw", "file")
	}

	orders, err := assignKeys(prevKeys, spans)
	if err != nil {
		return nil, err
	}

	origHash := SHA3Hex(src)
	m := mode & 0o777
	if m == 0 {
		m = 0o644
	}

	var meta bytes.Buffer
	fmt.Fprintf(&meta, "V %s\nL %s\nH %s\nB %d\nM %04o\n",
		MetaVersion, lang.String(), origHash, len(src), m)

	leaves := make([]Leaf, len(spans))
	cursor := 0
	for i, sp := range spans {
		if sp.start > cursor {
			trivia := src[cursor:sp.start]
			fmt.Fprintf(&meta, "T %d %s\n", len(trivia), hex.EncodeToString(trivia))
		}

		leafData := make([]byte, sp.end-sp.start)
		copy(leafData, src[sp.start:sp.end])
		leafHash := SHA3Hex(leafData)
		leafName := fmt.Sprintf("%s_%s_%s", orders[i], sp.kind, sp.label)

		leaves[i] = Leaf{
			Name:    leafName,
			Order:   orders[i],
			Kind:    sp.kind,
			Label:   sp.label,
			Data:    leafData,
			SHA3Hex: leafHash,
		}
		fmt.Fprintf(&meta, "F %s %d %s\n", leafName, len(leafData), leafHash)
		cursor = sp.end
	}

	if cursor < len(src) {
		trivia := src[cursor:]
		fmt.Fprintf(&meta, "T %d %s\n", len(trivia), hex.EncodeToString(trivia))
	}

	return &SplitResult{
		Leaves:      leaves,
		MetaData:    meta.Bytes(),
		OrigSHA3Hex: origHash,
		OrigLen:     len(src),
		Lang:        lang,
	}, nil
}

// Resplit splits src into FAST leaves + `_meta`, extracting prior ordering keys
// from prevMeta (when non-empty and valid) so untouched sibling leaves preserve
// their paths and hashes.
func Resplit(relPath string, src []byte, mode uint32, prevMeta []byte) (*SplitResult, error) {
	var prevKeys []PrevKey
	if len(prevMeta) > 0 {
		if pm, err := ParseMeta(prevMeta); err == nil {
			prevKeys = PrevKeysFromMeta(pm)
			if mode == 0 {
				mode = pm.Mode
			}
		}
	}
	return Split(relPath, src, mode, prevKeys)
}

// ---------------- Fractional Ordering Keys (ASCII Lexicographical) ----------------

func parseOrderKey(k string) (base int, digits []int, ok bool) {
	if len(k) < 5 {
		return 0, nil, false
	}
	for i := 0; i < 5; i++ {
		if !isASCIIDigit(k[i]) {
			return 0, nil, false
		}
		base = base*10 + int(k[i]-'0')
	}
	i := 5
	for i < len(k) {
		if k[i] != '_' || i+1 >= len(k) || !isASCIIDigit(k[i+1]) {
			return 0, nil, false
		}
		if len(digits) >= 60 {
			return 0, nil, false
		}
		digits = append(digits, int(k[i+1]-'0'))
		i += 2
	}
	return base, digits, true
}

func formatOrderKey(base int, digits []int) (string, error) {
	if base < 0 || base > 99999 {
		return "", ErrInvalid
	}
	var sb strings.Builder
	sb.Grow(5 + len(digits)*2)
	fmt.Fprintf(&sb, "%05d", base)
	for _, d := range digits {
		sb.WriteByte('_')
		sb.WriteByte(byte('0' + d))
	}
	return sb.String(), nil
}

// MidpointKey computes an ASCII lexicographically ordered fractional key
// strictly between lo and hi. Either lo or hi (or both) may be empty for open
// bounds.
func MidpointKey(lo, hi string) (string, error) {
	if lo == "" && hi == "" {
		return "00010", nil
	}

	if lo == "" && hi != "" {
		hb, hd, ok := parseOrderKey(hi)
		if !ok {
			return "", ErrInvalid
		}
		var out string
		var err error
		if hb >= 2 {
			out, err = formatOrderKey(hb/2, nil)
		} else if hb == 1 {
			out, err = formatOrderKey(0, nil)
		} else {
			idx := 0
			var od []int
			for idx < len(hd) && hd[idx] == 0 {
				od = append(od, 0)
				idx++
			}
			if idx >= len(hd) {
				return "", ErrInvalid
			}
			if hd[idx] >= 2 {
				od = append(od, hd[idx]/2)
			} else {
				od = append(od, 0, 5)
			}
			out, err = formatOrderKey(0, od)
		}
		if err != nil || out >= hi {
			return "", ErrInvalid
		}
		return out, nil
	}

	if lo != "" && hi == "" {
		lb, ld, ok := parseOrderKey(lo)
		if !ok {
			return "", ErrInvalid
		}
		var out string
		var err error
		if len(ld) == 0 && lb <= 99989 {
			out, err = formatOrderKey(lb+10, nil)
		} else if lb < 99999 {
			out, err = formatOrderKey(lb+1, nil)
		} else {
			if len(ld) >= 60 {
				return "", ErrInvalid
			}
			od := append(append([]int(nil), ld...), 5)
			out, err = formatOrderKey(lb, od)
		}
		if err != nil || lo >= out {
			return "", ErrInvalid
		}
		return out, nil
	}

	if lo >= hi {
		return "", ErrInvalid
	}
	lb, ld, ok := parseOrderKey(lo)
	if !ok {
		return "", ErrInvalid
	}
	hb, hd, ok := parseOrderKey(hi)
	if !ok {
		return "", ErrInvalid
	}

	var out string
	var err error
	if hb > lb {
		if len(ld) == 0 && hb-lb > 1 {
			out, err = formatOrderKey((lb+hb)/2, nil)
		} else if hb-lb > 1 {
			out, err = formatOrderKey(lb+(hb-lb)/2, nil)
		} else {
			if len(ld) > 0 && ld[len(ld)-1] < 8 {
				od := append([]int(nil), ld...)
				od[len(od)-1] = (ld[len(ld)-1] + 10) / 2
				out, err = formatOrderKey(lb, od)
			} else {
				if len(ld) >= 60 {
					return "", ErrInvalid
				}
				od := append(append([]int(nil), ld...), 5)
				out, err = formatOrderKey(lb, od)
			}
		}
	} else {
		idx := 0
		var od []int
		for {
			if len(od) >= 58 {
				return "", ErrInvalid
			}
			if idx < len(ld) && idx < len(hd) {
				if ld[idx] == hd[idx] {
					od = append(od, ld[idx])
					idx++
				} else if hd[idx]-ld[idx] > 1 {
					od = append(od, (ld[idx]+hd[idx])/2)
					break
				} else {
					for k := idx; k < len(ld) && len(od) < 59; k++ {
						od = append(od, ld[k])
					}
					od = append(od, 5)
					break
				}
			} else if idx >= len(ld) && idx < len(hd) {
				if hd[idx] >= 2 {
					od = append(od, hd[idx]/2)
					break
				} else if hd[idx] == 1 {
					od = append(od, 0, 5)
					break
				} else {
					od = append(od, 0)
					idx++
				}
			} else {
				return "", ErrInvalid
			}
		}
		out, err = formatOrderKey(lb, od)
	}

	if err != nil || lo >= out || out >= hi {
		return "", ErrInvalid
	}
	return out, nil
}

// ---------------- LCS-Aligned Key Assignment ----------------

func prevMatchesSpan(pk PrevKey, sp span) bool {
	return pk.Kind == sp.kind && pk.Label == sp.label
}

func assignKeys(prevKeys []PrevKey, spans []span) ([]string, error) {
	n := len(spans)
	if n == 0 {
		return nil, nil
	}
	orders := make([]string, n)

	if len(prevKeys) == 0 {
		for i := 0; i < n; i++ {
			if i < 9999 {
				orders[i] = fmt.Sprintf("%05d", (i+1)*10)
			} else {
				k, err := MidpointKey(orders[i-1], "")
				if err != nil {
					return nil, err
				}
				orders[i] = k
			}
		}
		return orders, nil
	}

	prevCount := len(prevKeys)
	prefix := 0
	for prefix < prevCount && prefix < n && prevMatchesSpan(prevKeys[prefix], spans[prefix]) {
		orders[prefix] = prevKeys[prefix].Order
		prefix++
	}
	suffix := 0
	for suffix < prevCount-prefix && suffix < n-prefix &&
		prevMatchesSpan(prevKeys[prevCount-1-suffix], spans[n-1-suffix]) {
		orders[n-1-suffix] = prevKeys[prevCount-1-suffix].Order
		suffix++
	}

	mm := prevCount - prefix - suffix
	nn := n - prefix - suffix

	if mm > 0 && nn > 0 {
		if mm <= 2000 && nn <= 2000 {
			dp := make([]uint32, (mm+1)*(nn+1))
			for r := mm; r > 0; r-- {
				for c := nn; c > 0; c-- {
					ri, ci := r-1, c-1
					if prevMatchesSpan(prevKeys[prefix+ri], spans[prefix+ci]) {
						dp[ri*(nn+1)+ci] = 1 + dp[(ri+1)*(nn+1)+(ci+1)]
					} else {
						a := dp[(ri+1)*(nn+1)+ci]
						b := dp[ri*(nn+1)+(ci+1)]
						if a >= b {
							dp[ri*(nn+1)+ci] = a
						} else {
							dp[ri*(nn+1)+ci] = b
						}
					}
				}
			}
			r, c := 0, 0
			for r < mm && c < nn {
				if prevMatchesSpan(prevKeys[prefix+r], spans[prefix+c]) {
					orders[prefix+c] = prevKeys[prefix+r].Order
					r++
					c++
				} else if dp[(r+1)*(nn+1)+c] >= dp[r*(nn+1)+(c+1)] {
					r++
				} else {
					c++
				}
			}
		} else {
			r, c := 0, 0
			for r < mm && c < nn {
				for k := r; k < mm; k++ {
					if prevMatchesSpan(prevKeys[prefix+k], spans[prefix+c]) {
						orders[prefix+c] = prevKeys[prefix+k].Order
						r = k + 1
						break
					}
				}
				c++
			}
		}
	}

	// Verify anchors are strictly ascending; drop any inconsistent anchor.
	lastAnchor := ""
	for i := 0; i < n; i++ {
		if orders[i] != "" {
			if lastAnchor != "" && lastAnchor >= orders[i] {
				orders[i] = ""
			} else {
				lastAnchor = orders[i]
			}
		}
	}

	// Fill unmatched runs using fractional midpoint keys.
	for i := 0; i < n; {
		if orders[i] != "" {
			i++
			continue
		}
		runStart := i
		for i < n && orders[i] == "" {
			i++
		}
		runEnd := i
		lo := ""
		if runStart > 0 {
			lo = orders[runStart-1]
		}
		hi := ""
		if runEnd < n {
			hi = orders[runEnd]
		}
		curLo := lo
		for k := runStart; k < runEnd; k++ {
			mid, err := MidpointKey(curLo, hi)
			if err != nil {
				return nil, err
			}
			orders[k] = mid
			curLo = mid
		}
	}

	return orders, nil
}

// ---------------- ASCII & Formatting Helpers ----------------

func isASCIIAlpha(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isASCIILower(c byte) bool {
	return c >= 'a' && c <= 'z'
}

func isASCIIDigit(c byte) bool {
	return c >= '0' && c <= '9'
}

func isASCIIAlnum(c byte) bool {
	return isASCIIAlpha(c) || isASCIIDigit(c)
}

func isIdentStart(c byte) bool {
	return isASCIIAlpha(c) || c == '_'
}

func isIdentChar(c byte) bool {
	return isASCIIAlnum(c) || c == '_'
}

func isValidHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func parseUint(s string) (uint64, bool) {
	if len(s) == 0 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if !isASCIIDigit(s[i]) {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func sanitizeLabel(src []byte) string {
	var out [40]byte
	w := 0
	prevUS := true
	for i := 0; i < len(src) && w < 40; i++ {
		c := src[i]
		if isASCIIAlnum(c) || c == '-' {
			out[w] = c
			w++
			prevUS = false
		} else if c == '_' || !prevUS {
			if !prevUS && w < 40 {
				out[w] = '_'
				w++
				prevUS = true
			}
		}
	}
	for w > 0 && out[w-1] == '_' {
		w--
	}
	if w == 0 {
		return "anon"
	}
	return string(out[:w])
}

func isBinary(src []byte) bool {
	check := len(src)
	if check > 8192 {
		check = 8192
	}
	return check > 0 && bytes.IndexByte(src[:check], 0) >= 0
}
