package fastproj_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/danmestas/fslite/internal/fastproj"
)

func TestSHA3Vectors(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want string
	}{
		{"empty", nil, "a7ffc6f8bf1ed76651c14756a061d662f580ff4de43b49fa82d80a4b80f8434a"},
		{"abc", []byte("abc"), "3a985da74fe225b2045c172d6bd390bd855f086e3e9d525b46bfe24511431532"},
		{"nist448", []byte("abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq"), "41c0dba2a9d6240849100376a8235e2c82e1b9998a999e21db32dd97496d3376"},
		{"1M_a", bytes.Repeat([]byte{'a'}, 1000000), "5c8875ae474a3634ba4fd55ec85bffd661f32aca75c6d699d0cdcb6c115891c1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := fastproj.SHA3Hex(tc.in); got != tc.want {
				t.Fatalf("SHA3Hex = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestLibfastWireCompatibilityVectors(t *testing.T) {
	zigSrc := "const std = @import(\"std\");\n" +
		"pub const LIMIT: usize = 32;\n" +
		"pub const Pair = struct { a: u32, b: u32 };\n" +
		"pub fn sum(p: Pair) u32 {\n" +
		"  return p.a + p.b;\n" +
		"}\n" +
		"test \"sum works\" {\n" +
		"  try std.testing.expectEqual(@as(u32, 5), sum(.{ .a = 2, .b = 3 }));\n" +
		"}\n"
	wantZigMeta := "V fast-meta-v1\n" +
		"L zig\n" +
		"H 702329a98af83d88ac134d466e85a91f78320799b12c59c84c2498813b11add4\n" +
		"B 240\n" +
		"M 0644\n" +
		"F 00010_const_std 28 2f3fad79732d812056e72201682f77260d0240e58deb4ed76307a9e978556978\n" +
		"F 00020_const_LIMIT 29 eecfd6afa449f7e3ec42e8165b44aeebe73aa3b1800a41e0518071188c9be499\n" +
		"F 00030_container_Pair 44 001908d383aeba993e4807819f79479cf6eed3c1b1b1b25dec3c8ebc4524ab74\n" +
		"F 00040_fn_sum 48 214e3cd744e4bb08dfcc934b6e79e1a731057400368cf78d5c3fc5efe80bafaf\n" +
		"F 00050_test_sum_works 91 2f53341590415b853592fc6cb5f928c688848d8d0863798b9715c09d84b7bf0f\n"

	res, err := fastproj.Split("src/net.zig", []byte(zigSrc), 0o644, nil)
	if err != nil {
		t.Fatalf("Split zig: %v", err)
	}
	if string(res.MetaData) != wantZigMeta {
		t.Fatalf("zig _meta mismatch:\ngot:\n%s\nwant:\n%s", res.MetaData, wantZigMeta)
	}

	cV1 := "/* header */\n" +
		"#include <stdint.h>\n" +
		"int alpha(void) { return 1; }\n" +
		"int gamma(void) { return 3; }\n"
	wantCV1Meta := "V fast-meta-v1\n" +
		"L c\n" +
		"H c4c52c977c125972ca4726d71a1b773eaf36c1b98f714f59753e5b3a905a8cb5\n" +
		"B 93\n" +
		"M 0644\n" +
		"T 13 2f2a20686561646572202a2f0a\n" +
		"F 00010_pp_stdint_h 20 e6d0454637eb398ea46aa3062071fda9077aa5e67aa6486a84888ed36630389a\n" +
		"F 00020_fn_alpha 30 579ef26981f09358358076341c083168c08bba8ec1f42214cc6e94103639be84\n" +
		"F 00030_fn_gamma 30 67675b710f914b68b5cc6818d61165f16fbcc57f894cbcd942e29cd841dcc325\n"

	r1, err := fastproj.Split("a.c", []byte(cV1), 0o644, nil)
	if err != nil {
		t.Fatalf("Split cV1: %v", err)
	}
	if string(r1.MetaData) != wantCV1Meta {
		t.Fatalf("cV1 _meta mismatch:\ngot:\n%s\nwant:\n%s", r1.MetaData, wantCV1Meta)
	}

	cV2 := "/* header */\n" +
		"#include <stdint.h>\n" +
		"int alpha(void) { return 1; }\n" +
		"int beta(void) { return 2; }\n" +
		"int gamma(void) { return 3; }\n"
	wantCV2Meta := "V fast-meta-v1\n" +
		"L c\n" +
		"H c89adfdd9bbf123dcc49c1b01b7ff4d9998c4f3141cee086541804b22c3e3035\n" +
		"B 122\n" +
		"M 0644\n" +
		"T 13 2f2a20686561646572202a2f0a\n" +
		"F 00010_pp_stdint_h 20 e6d0454637eb398ea46aa3062071fda9077aa5e67aa6486a84888ed36630389a\n" +
		"F 00020_fn_alpha 30 579ef26981f09358358076341c083168c08bba8ec1f42214cc6e94103639be84\n" +
		"F 00025_fn_beta 29 b1e531d2fc199bd75f126b471a09e75b1d1ebba7d2dc91084f9e2d352282059b\n" +
		"F 00030_fn_gamma 30 67675b710f914b68b5cc6818d61165f16fbcc57f894cbcd942e29cd841dcc325\n"

	r2, err := fastproj.Resplit("a.c", []byte(cV2), 0o644, r1.MetaData)
	if err != nil {
		t.Fatalf("Resplit cV2: %v", err)
	}
	if string(r2.MetaData) != wantCV2Meta {
		t.Fatalf("cV2 _meta mismatch:\ngot:\n%s\nwant:\n%s", r2.MetaData, wantCV2Meta)
	}

	goSrc := "package demo\n\n" +
		"import (\n" +
		"  \"fmt\"\n" +
		")\n\n" +
		"type Box struct {\n" +
		"  Val int\n" +
		"}\n\n" +
		"func (b *Box) Show() string {\n" +
		"  return fmt.Sprintf(\"%d\", b.Val)\n" +
		"}\n"
	wantGoMeta := "V fast-meta-v1\n" +
		"L go\n" +
		"H a67c1b9896da3574a9f6ec42c9c5fb2ef76925e15943d5f47e8b68f9aee2f803\n" +
		"B 131\n" +
		"M 0644\n" +
		"F 00010_top_pkg_demo 13 a0ab220d5c86f26ca294e7225ef1f1bbc461e57557220049118579db4b06d30b\n" +
		"T 1 0a\n" +
		"F 00020_import_import 19 92cf6263e8e4e2f115768c484184d256083e99dc8fca24dd80471a7c4d2959e8\n" +
		"T 1 0a\n" +
		"F 00030_type_Box 30 30e6fc315eaeac795fd8bacafbdc562a3b468eb7b6d184cf4af168d46d0ed43f\n" +
		"T 1 0a\n" +
		"F 00040_fn_Show 66 fa4aa3dc2f16b6eca1be27d1cfba638f31910644165ce0d7de9e6b80acfd3f00\n"

	rGo, err := fastproj.Split("src/demo.go", []byte(goSrc), 0o644, nil)
	if err != nil {
		t.Fatalf("Split go: %v", err)
	}
	if string(rGo.MetaData) != wantGoMeta {
		t.Fatalf("go _meta mismatch:\ngot:\n%s\nwant:\n%s", rGo.MetaData, wantGoMeta)
	}
}

func assertRoundtrip(t *testing.T, relPath string, src []byte, minLeaves int) {
	t.Helper()
	res, err := fastproj.Split(relPath, src, 0o644, nil)
	if err != nil {
		t.Fatalf("%s: Split: %v", relPath, err)
	}
	if len(res.Leaves) < minLeaves {
		t.Fatalf("%s: got %d leaves, want >= %d", relPath, len(res.Leaves), minLeaves)
	}
	leafMap := make(map[string][]byte, len(res.Leaves)+1)
	for _, lf := range res.Leaves {
		leafMap[lf.Name] = lf.Data
	}
	// Inject a read-only header closure to verify Join ignores .ro entries.
	leafMap[".__header__.ro"] = []byte("// ignored closure\n")

	joined, meta, err := fastproj.Join(res.MetaData, leafMap, true)
	if err != nil {
		t.Fatalf("%s: Join: %v", relPath, err)
	}
	if !bytes.Equal(joined, src) {
		t.Fatalf("%s: joined bytes differ from source (got %dB, want %dB)", relPath, len(joined), len(src))
	}
	if meta.OrigLen != len(src) {
		t.Fatalf("%s: meta.OrigLen=%d, want %d", relPath, meta.OrigLen, len(src))
	}
}

func TestEdgeCasesAndMultiLangRoundtrip(t *testing.T) {
	assertRoundtrip(t, "empty.c", nil, 0)

	bin := make([]byte, 512)
	for i := range bin {
		bin[i] = byte(i)
	}
	assertRoundtrip(t, "blob.c", bin, 1)

	crlf := "#include <stdio.h>\r\n\r\nint add(int a, int b) {\r\n  return a + b;\r\n}\r\nint sub(int a, int b) { return a - b; }"
	assertRoundtrip(t, "win.c", []byte(crlf), 3)

	weird := "#define STR(x) #x\n/* comment */\nstatic inline void nop_op(void) { __asm__ volatile (\"nop\"); }\n#ifdef UNBALANCED_TEST\nvoid broken_sig(void) {\n#endif\n"
	assertRoundtrip(t, "weird.c", []byte(weird), 1)

	pySrc := "\"\"\"Module docstring.\"\"\"\nimport os\nLIMIT = 100\n\n@staticmethod\ndef greet(name: str) -> str:\n    msg = \"\"\"hello\ndef fake(): pass\n\"\"\"\n    return msg + name\n\nclass Worker:\n    def run(self):\n        return LIMIT\n"
	assertRoundtrip(t, "src/demo.py", []byte(pySrc), 4)

	rsSrc := "use std::fmt;\n\n#[derive(Debug)]\npub struct Ref<'a> {\n  pub name: &'a str,\n}\n\npub fn raw_text() -> &'static str {\n  r#\"contains } and \" quotes\"#\n}\n"
	assertRoundtrip(t, "src/demo.rs", []byte(rsSrc), 3)

	erlSrc := "-module(math_util).\n-export([add/2, mul/2]).\n\nadd(A, B) ->\n  A + B.\n\nmul(A, B) ->\n  A * B.\n"
	assertRoundtrip(t, "src/demo.erl", []byte(erlSrc), 4)

	exSrc := "defmodule MathUtil do\n  def add(a, b) do\n    a + b\n  end\nend\n"
	assertRoundtrip(t, "src/demo.ex", []byte(exSrc), 1)

	rbSrc := "require 'json'\n\ndef double(x)\n  return 0 if x == 0\n  x * 2\nend\n"
	assertRoundtrip(t, "src/demo.rb", []byte(rbSrc), 2)

	jsSrc := "import x from 'm'\nconst LIMIT = 42\nexport function add(a, b) {\n  return a + b;\n}\n"
	assertRoundtrip(t, "src/demo.ts", []byte(jsSrc), 3)

	if got := fastproj.DetectLang("src/repo/alphaindex.zig/00010_fn_baz"); got != fastproj.LangZig {
		t.Fatalf("DetectLang on leaf path = %v, want LangZig", got)
	}
}

func TestFractionalKeys(t *testing.T) {
	k, err := fastproj.MidpointKey("00010", "00020")
	if err != nil || k != "00015" {
		t.Fatalf("MidpointKey(00010, 00020) = (%q, %v), want 00015", k, err)
	}
	k, err = fastproj.MidpointKey("00010", "00011")
	if err != nil || k != "00010_5" {
		t.Fatalf("MidpointKey(00010, 00011) = (%q, %v), want 00010_5", k, err)
	}
	if !("00010" < k && k < "00011") {
		t.Fatalf("ordering broken: %q", k)
	}

	prev := "00010"
	for i := 0; i < 30; i++ {
		mid, err := fastproj.MidpointKey(prev, "00011")
		if err != nil {
			t.Fatalf("right-half iter %d: %v", i, err)
		}
		if !(prev < mid && mid < "00011") {
			t.Fatalf("right-half order violation: %q < %q < 00011", prev, mid)
		}
		prev = mid
	}

	prev = "00011"
	for i := 0; i < 30; i++ {
		mid, err := fastproj.MidpointKey("00010", prev)
		if err != nil {
			t.Fatalf("left-half iter %d: %v", i, err)
		}
		if !("00010" < mid && mid < prev) {
			t.Fatalf("left-half order violation: 00010 < %q < %q", mid, prev)
		}
		prev = mid
	}
}

func TestPathTraversalAndHashVerification(t *testing.T) {
	emptyHash := "a7ffc6f8bf1ed76651c14756a061d662f580ff4de43b49fa82d80a4b80f8434a"
	badMetas := []string{
		"V fast-meta-v1\nL c\nH " + emptyHash + "\nB 0\nF ../evil 0 " + emptyHash + "\n",
		"V fast-meta-v1\nL c\nH " + emptyHash + "\nB 0\nF /etc/passwd 0 " + emptyHash + "\n",
		"V fast-meta-v1\nL c\nH " + emptyHash + "\nB 0\nF foo.__header__.ro 0 " + emptyHash + "\n",
	}
	for i, bm := range badMetas {
		_, _, err := fastproj.Join([]byte(bm), nil, true)
		if !errors.Is(err, fastproj.ErrPathTraversal) {
			t.Fatalf("case %d: got err=%v, want ErrPathTraversal", i, err)
		}
	}

	// Corrupt leaf content must trigger ErrHashMismatch.
	res, err := fastproj.Split("a.c", []byte("int f(void) { return 1; }\n"), 0o644, nil)
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	leaves := map[string][]byte{
		res.Leaves[0].Name: []byte("int f(void) { return 2; }\n"),
	}
	if _, _, err := fastproj.Join(res.MetaData, leaves, true); !errors.Is(err, fastproj.ErrHashMismatch) {
		t.Fatalf("corrupted leaf: got err=%v, want ErrHashMismatch", err)
	}

	// Missing leaf must trigger ErrNotFound.
	if _, _, err := fastproj.Join(res.MetaData, map[string][]byte{}, true); !errors.Is(err, fastproj.ErrNotFound) {
		t.Fatalf("missing leaf: got err=%v, want ErrNotFound", err)
	}

	// Corrupt header meta must fail ParseMeta.
	if _, err := fastproj.ParseMeta([]byte("not a meta\n")); !errors.Is(err, fastproj.ErrInvalid) {
		t.Fatalf("invalid meta: got err=%v, want ErrInvalid", err)
	}

	// ValidLeafName sanity.
	for _, bad := range []string{"", "_meta", ".hidden", "x.__header__.ro", "a/b", "a\\b", strings.Repeat("a", 201)} {
		if fastproj.ValidLeafName(bad) {
			t.Errorf("ValidLeafName(%q) = true, want false", bad)
		}
	}
}
