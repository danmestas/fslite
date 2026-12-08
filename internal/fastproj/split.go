package fastproj

import (
	"bytes"
	"fmt"
)

type span struct {
	start int
	end   int
	kind  string
	label string
}

func pushSpan(sl []span, start, end int, kind, label string) []span {
	if end <= start {
		return sl
	}
	if len(sl) > 0 && start < sl[len(sl)-1].end {
		start = sl[len(sl)-1].end
		if end <= start {
			return sl
		}
	}
	if kind == "" {
		kind = "top"
	}
	if label == "" {
		label = "anon"
	}
	return append(sl, span{
		start: start,
		end:   end,
		kind:  kind,
		label: sanitizeLabel([]byte(label)),
	})
}

func skipWSAndComments(s []byte, end, i int, lang Lang) int {
	for i < end {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\r' || c == '\n' {
			i++
			continue
		}
		if (lang == LangC || lang == LangZig || lang == LangGo ||
			lang == LangRust || lang == LangJS || lang == LangJava) &&
			c == '/' && i+1 < end && s[i+1] == '/' {
			i += 2
			for i < end && s[i] != '\n' {
				i++
			}
			continue
		}
		if (lang == LangC || lang == LangGo || lang == LangRust ||
			lang == LangJS || lang == LangJava) &&
			c == '/' && i+1 < end && s[i+1] == '*' {
			depth := 1
			i += 2
			for i < end && depth > 0 {
				if lang == LangRust && s[i] == '/' && i+1 < end && s[i+1] == '*' {
					depth++
					i += 2
				} else if s[i] == '*' && i+1 < end && s[i+1] == '/' {
					depth--
					i += 2
				} else {
					i++
				}
			}
			continue
		}
		break
	}
	return i
}

func consumeLineEnd(s []byte, n, i int) int {
	q := i
	for q < n && (s[q] == ' ' || s[q] == '\t' || s[q] == '\r') {
		q++
	}
	if q < n && s[q] == '\n' {
		return q + 1
	}
	return i
}

func wordEq(w []byte, kw string) bool {
	return len(w) == len(kw) && string(w) == kw
}

func nextWord(s []byte, end int, pos *int, lang Lang) ([]byte, bool) {
	i := skipWSAndComments(s, end, *pos, lang)
	if i >= end {
		*pos = end
		return nil, false
	}
	if !isIdentStart(s[i]) {
		*pos = i
		return nil, false
	}
	start := i
	i++
	for i < end && isIdentChar(s[i]) {
		i++
	}
	*pos = i
	return s[start:i], true
}

func classifyCSpan(s []byte, start, end int) (kind, label string) {
	p := skipWSAndComments(s, end, start, LangC)
	if p < end && s[p] == '#' {
		p++
		for p < end && (s[p] == ' ' || s[p] == '\t') {
			p++
		}
		if w, ok := nextWord(s, end, &p, LangC); ok {
			if wordEq(w, "include") {
				for p < end && (s[p] == ' ' || s[p] == '\t' || s[p] == '<' || s[p] == '"') {
					p++
				}
				is := p
				for p < end && s[p] != '>' && s[p] != '"' && s[p] != '\n' && s[p] != '\r' {
					p++
				}
				return "pp", sanitizeLabel(s[is:p])
			}
			if wordEq(w, "define") || wordEq(w, "undef") ||
				wordEq(w, "ifdef") || wordEq(w, "ifndef") {
				if w2, ok := nextWord(s, end, &p, LangC); ok {
					return "pp", sanitizeLabel(w2)
				}
			}
			return "pp", sanitizeLabel(w)
		}
		return "pp", "directive"
	}

	last := end
	for last > start && (s[last-1] == ' ' || s[last-1] == '\t' || s[last-1] == '\r' || s[last-1] == '\n') {
		last--
	}
	hasSemi := last > start && s[last-1] == ';'
	hasBrace := false
	firstBrace := end
	for i := p; i < last; i++ {
		if s[i] == '{' {
			hasBrace = true
			firstBrace = i
			break
		}
		if s[i] == '"' || s[i] == '\'' {
			q := s[i]
			i++
			for i < last && s[i] != q {
				if s[i] == '\\' && i+1 < last {
					i++
				}
				i++
			}
		}
	}

	if hasBrace && !hasSemi {
		pd := 0
		j := firstBrace
		foundLParen := false
		for j > p {
			j--
			if s[j] == ')' {
				pd++
			} else if s[j] == '(' {
				if pd > 0 {
					pd--
				}
				if pd == 0 {
					foundLParen = true
					break
				}
			}
		}
		if foundLParen {
			for j > p && (s[j-1] == ' ' || s[j-1] == '\t' || s[j-1] == '\r' || s[j-1] == '\n') {
				j--
			}
			idEnd := j
			for j > p && isIdentChar(s[j-1]) {
				j--
			}
			if idEnd > j && isIdentStart(s[j]) {
				return "fn", sanitizeLabel(s[j:idEnd])
			}
		}
		return "top", "block"
	}

	cur := p
	isTypedef, isStruct, isEnum := false, false, false
	if w, ok := nextWord(s, last, &cur, LangC); ok {
		switch string(w) {
		case "typedef":
			isTypedef = true
		case "struct", "union":
			isStruct = true
		case "enum":
			isEnum = true
		}
	}

	var best []byte
	bd, pd := 0, 0
	cur = p
	for cur < last {
		cur = skipWSAndComments(s, last, cur, LangC)
		if cur >= last {
			break
		}
		if s[cur] == '{' {
			bd++
			cur++
			continue
		}
		if s[cur] == '}' {
			if bd > 0 {
				bd--
			}
			cur++
			continue
		}
		if s[cur] == '(' {
			pd++
			cur++
			continue
		}
		if s[cur] == ')' {
			if pd > 0 {
				pd--
			}
			cur++
			continue
		}
		if s[cur] == '"' || s[cur] == '\'' {
			q := s[cur]
			cur++
			for cur < last && s[cur] != q {
				if s[cur] == '\\' && cur+1 < last {
					cur++
				}
				cur++
			}
			if cur < last {
				cur++
			}
			continue
		}
		if bd == 0 && pd == 0 && (s[cur] == '=' || s[cur] == '[') && best != nil {
			break
		}
		if bd == 0 && pd == 0 && isIdentStart(s[cur]) {
			ws := cur
			cur++
			for cur < last && isIdentChar(s[cur]) {
				cur++
			}
			w := s[ws:cur]
			switch string(w) {
			case "static", "const", "extern", "volatile", "unsigned", "signed",
				"long", "short", "int", "char", "void", "double", "float",
				"struct", "union", "enum", "typedef", "inline", "register":
			default:
				best = w
			}
			continue
		}
		cur++
	}

	switch {
	case isTypedef:
		kind = "typedef"
	case isStruct:
		kind = "struct"
	case isEnum:
		kind = "enum"
	default:
		kind = "var"
	}
	if best != nil {
		label = sanitizeLabel(best)
	} else {
		label = "anon"
	}
	return kind, label
}

func classifyZigSpan(s []byte, start, end int) (kind, label string) {
	p := start
	for {
		w, ok := nextWord(s, end, &p, LangZig)
		if !ok {
			break
		}
		if wordEq(w, "pub") || wordEq(w, "export") || wordEq(w, "extern") ||
			wordEq(w, "inline") || wordEq(w, "noinline") || wordEq(w, "threadlocal") {
			q := skipWSAndComments(s, end, p, LangZig)
			if q < end && s[q] == '"' {
				q++
				for q < end && s[q] != '"' {
					if s[q] == '\\' && q+1 < end {
						q++
					}
					q++
				}
				if q < end {
					q++
				}
				p = q
			}
			continue
		}
		if wordEq(w, "fn") {
			if nm, ok := nextWord(s, end, &p, LangZig); ok {
				return "fn", sanitizeLabel(nm)
			}
			return "fn", "anon"
		}
		if wordEq(w, "test") {
			q := skipWSAndComments(s, end, p, LangZig)
			if q < end && s[q] == '"' {
				q++
				ts := q
				for q < end && s[q] != '"' {
					if s[q] == '\\' && q+1 < end {
						q++
					}
					q++
				}
				return "test", sanitizeLabel(s[ts:q])
			}
			if nm, ok := nextWord(s, end, &p, LangZig); ok {
				return "test", sanitizeLabel(nm)
			}
			return "test", "anon"
		}
		if wordEq(w, "const") || wordEq(w, "var") {
			isConst := wordEq(w, "const")
			lbl := "anon"
			if nm, ok := nextWord(s, end, &p, LangZig); ok {
				lbl = sanitizeLabel(nm)
			}
			isContainer := false
			if isConst {
				scan := p
				for scan < end && s[scan] != '=' && s[scan] != ';' {
					scan++
				}
				if scan < end && s[scan] == '=' {
					scan++
					for {
						rhs, ok := nextWord(s, end, &scan, LangZig)
						if !ok {
							break
						}
						if wordEq(rhs, "packed") || wordEq(rhs, "extern") {
							continue
						}
						if wordEq(rhs, "struct") || wordEq(rhs, "enum") ||
							wordEq(rhs, "union") || wordEq(rhs, "opaque") {
							isContainer = true
						}
						break
					}
				}
			}
			if isContainer {
				return "container", lbl
			}
			if isConst {
				return "const", lbl
			}
			return "var", lbl
		}
		if wordEq(w, "comptime") {
			return "top", "comptime"
		}
		return "top", sanitizeLabel(w)
	}
	return "top", "anon"
}

func classifyGoSpan(s []byte, start, end int) (kind, label string) {
	p := start
	w, ok := nextWord(s, end, &p, LangGo)
	if !ok {
		return "top", "anon"
	}
	if wordEq(w, "func") {
		q := skipWSAndComments(s, end, p, LangGo)
		if q < end && s[q] == '(' {
			pd := 1
			q++
			for q < end && pd > 0 {
				if s[q] == '(' {
					pd++
				} else if s[q] == ')' {
					pd--
				}
				q++
			}
			p = q
		}
		if nm, ok := nextWord(s, end, &p, LangGo); ok {
			return "fn", sanitizeLabel(nm)
		}
		return "fn", "anon"
	}
	if wordEq(w, "type") {
		if nm, ok := nextWord(s, end, &p, LangGo); ok {
			return "type", sanitizeLabel(nm)
		}
		return "type", "group"
	}
	if wordEq(w, "import") {
		return "import", "import"
	}
	if wordEq(w, "const") || wordEq(w, "var") {
		k := "var"
		if wordEq(w, "const") {
			k = "const"
		}
		if nm, ok := nextWord(s, end, &p, LangGo); ok {
			return k, sanitizeLabel(nm)
		}
		return k, "group"
	}
	if wordEq(w, "package") {
		if nm, ok := nextWord(s, end, &p, LangGo); ok {
			if len(nm) > 40 {
				nm = nm[:40]
			}
			return "top", sanitizeLabel([]byte(fmt.Sprintf("pkg_%s", nm)))
		}
		return "top", "package"
	}
	return "top", sanitizeLabel(w)
}

func classifyRustSpan(s []byte, start, end int) (kind, label string) {
	p := start
	for {
		p = skipWSAndComments(s, end, p, LangRust)
		if p < end && s[p] == '#' {
			q := p + 1
			if q < end && s[q] == '!' {
				q++
			}
			if q < end && s[q] == '[' {
				d := 1
				q++
				for q < end && d > 0 {
					if s[q] == '[' {
						d++
					} else if s[q] == ']' {
						d--
					}
					q++
				}
				p = q
				continue
			}
		}
		break
	}

	for {
		w, ok := nextWord(s, end, &p, LangRust)
		if !ok {
			break
		}
		if wordEq(w, "pub") {
			q := skipWSAndComments(s, end, p, LangRust)
			if q < end && s[q] == '(' {
				pd := 1
				q++
				for q < end && pd > 0 {
					if s[q] == '(' {
						pd++
					} else if s[q] == ')' {
						pd--
					}
					q++
				}
				p = q
			}
			continue
		}
		if wordEq(w, "async") || wordEq(w, "unsafe") || wordEq(w, "extern") || wordEq(w, "default") {
			q := skipWSAndComments(s, end, p, LangRust)
			if q < end && s[q] == '"' {
				q++
				for q < end && s[q] != '"' {
					q++
				}
				if q < end {
					q++
				}
				p = q
			}
			continue
		}
		switch string(w) {
		case "fn", "struct", "enum", "trait", "impl", "mod", "const", "static", "type", "use":
			k := string(w)
			if len(k) > 15 {
				k = k[:15]
			}
			if nm, ok := nextWord(s, end, &p, LangRust); ok {
				return k, sanitizeLabel(nm)
			}
			return k, "anon"
		case "macro_rules":
			q := skipWSAndComments(s, end, p, LangRust)
			if q < end && s[q] == '!' {
				p = q + 1
			}
			if nm, ok := nextWord(s, end, &p, LangRust); ok {
				return "macro", sanitizeLabel(nm)
			}
			return "macro", "anon"
		}
		return "top", sanitizeLabel(w)
	}
	return "top", "anon"
}

func classifyJSJavaSpan(s []byte, start, end int, lang Lang) (kind, label string) {
	p := start
	for {
		p = skipWSAndComments(s, end, p, lang)
		if p < end && s[p] == '@' {
			p++
			for p < end && (isIdentChar(s[p]) || s[p] == '.') {
				p++
			}
			if p < end && s[p] == '(' {
				pd := 1
				p++
				for p < end && pd > 0 {
					if s[p] == '(' {
						pd++
					} else if s[p] == ')' {
						pd--
					}
					p++
				}
			}
			continue
		}
		break
	}

	for {
		w, ok := nextWord(s, end, &p, lang)
		if !ok {
			break
		}
		switch string(w) {
		case "export", "default", "async", "declare", "public", "private",
			"protected", "abstract", "final", "static", "sealed":
			continue
		case "function":
			kind = "fn"
		case "class", "record":
			kind = "class"
		case "interface", "type":
			kind = "type"
		case "enum":
			kind = "enum"
		case "import":
			kind = "import"
		case "package":
			kind = "top"
		case "const":
			kind = "const"
		case "let", "var":
			kind = "var"
		default:
			return "top", sanitizeLabel(w)
		}
		if nm, ok := nextWord(s, end, &p, lang); ok {
			return kind, sanitizeLabel(nm)
		}
		return kind, "anon"
	}
	return "top", "anon"
}

func classifyBraceSpan(s []byte, start, end int, lang Lang) (string, string) {
	switch lang {
	case LangC:
		return classifyCSpan(s, start, end)
	case LangZig:
		return classifyZigSpan(s, start, end)
	case LangGo:
		return classifyGoSpan(s, start, end)
	case LangRust:
		return classifyRustSpan(s, start, end)
	default:
		return classifyJSJavaSpan(s, start, end, lang)
	}
}

func splitBraceLang(s []byte, lang Lang) []span {
	var out []span
	n := len(s)
	i := 0
	braceD, parenD, brackD := 0, 0, 0
	atLineStart := true
	inDecl := false
	declStart := 0
	cSeenEq := false
	cNeedsSemi := false
	var prevSigCh byte

	for i < n {
		c := s[i]

		if !inDecl && (c == ' ' || c == '\t' || c == '\r' || c == '\n') {
			if c == '\n' {
				atLineStart = true
			}
			i++
			continue
		}

		// Line comment.
		if c == '/' && i+1 < n && s[i+1] == '/' {
			j := i + 2
			for j < n && s[j] != '\n' {
				j++
			}
			i = j
			continue
		}

		// Block comment.
		if lang != LangZig && c == '/' && i+1 < n && s[i+1] == '*' {
			depth := 1
			j := i + 2
			for j < n && depth > 0 {
				if lang == LangRust && s[j] == '/' && j+1 < n && s[j+1] == '*' {
					depth++
					j += 2
				} else if s[j] == '*' && j+1 < n && s[j+1] == '/' {
					depth--
					j += 2
				} else {
					j++
				}
			}
			i = j
			atLineStart = false
			continue
		}

		// C preprocessor directive at top level.
		if lang == LangC && c == '#' && atLineStart {
			j := i + 1
			for j < n {
				for j < n && s[j] != '\n' {
					j++
				}
				if j < n {
					k := j
					if k > i && s[k-1] == '\r' {
						k--
					}
					if k > i && s[k-1] == '\\' {
						j++
						continue
					}
					j++
				}
				break
			}
			if !inDecl && braceD == 0 && parenD == 0 && brackD == 0 {
				kind, label := classifyCSpan(s, i, j)
				out = pushSpan(out, i, j, kind, label)
			}
			i = j
			atLineStart = true
			continue
		}

		if !inDecl {
			inDecl = true
			declStart = i
			cSeenEq = false
			cNeedsSemi = false
			prevSigCh = 0
		}

		// Zig multiline string literal: \\ ... \n
		if lang == LangZig && c == '\\' && i+1 < n && s[i+1] == '\\' {
			i += 2
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}

		// Rust raw string r#"..."#
		if lang == LangRust && c == 'r' && i+1 < n && (s[i+1] == '"' || s[i+1] == '#') {
			hashes := 0
			j := i + 1
			for j < n && s[j] == '#' {
				hashes++
				j++
			}
			if j < n && s[j] == '"' {
				j++
				for j < n {
					if s[j] == '"' {
						h := 0
						k := j + 1
						for k < n && h < hashes && s[k] == '#' {
							h++
							k++
						}
						if h == hashes {
							j = k
							break
						}
					}
					j++
				}
				i = j
				atLineStart = false
				continue
			}
		}

		// Double-quoted or backtick string literal.
		if c == '"' || ((lang == LangGo || lang == LangJS) && c == '`') {
			q := c
			i++
			for i < n {
				if q != '`' && s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == q {
					i++
					break
				}
				i++
			}
			atLineStart = false
			prevSigCh = q
			continue
		}

		// Single-quoted literal (handle Rust lifetimes).
		if c == '\'' {
			isCharLit := true
			if lang == LangRust {
				if !(i+2 < n && s[i+1] != '\\' && s[i+2] == '\'') &&
					!(i+1 < n && s[i+1] == '\\') {
					isCharLit = false
				}
			}
			if isCharLit {
				i++
				for i < n {
					if s[i] == '\\' && i+1 < n {
						i += 2
						continue
					}
					if s[i] == '\'' {
						i++
						break
					}
					if s[i] == '\n' {
						break
					}
					i++
				}
				atLineStart = false
				continue
			}
			i++
			atLineStart = false
			prevSigCh = '\''
			continue
		}

		if c == '{' {
			if lang == LangC && braceD == 0 && parenD == 0 && brackD == 0 {
				if cSeenEq {
					cNeedsSemi = true
				} else if prevSigCh != ')' && prevSigCh != '"' {
					tp := declStart
					for {
						tw, ok := nextWord(s, i, &tp, LangC)
						if !ok {
							break
						}
						if wordEq(tw, "static") || wordEq(tw, "const") ||
							wordEq(tw, "extern") || wordEq(tw, "volatile") {
							continue
						}
						if wordEq(tw, "typedef") || wordEq(tw, "struct") ||
							wordEq(tw, "union") || wordEq(tw, "enum") {
							cNeedsSemi = true
						}
						break
					}
				}
			}
			braceD++
			atLineStart = false
			prevSigCh = '{'
			i++
			continue
		}
		if c == '(' {
			parenD++
			atLineStart = false
			prevSigCh = '('
			i++
			continue
		}
		if c == ')' {
			if parenD > 0 {
				parenD--
			}
			atLineStart = false
			prevSigCh = ')'
			i++
			continue
		}
		if c == '[' {
			brackD++
			atLineStart = false
			prevSigCh = '['
			i++
			continue
		}
		if c == ']' {
			if brackD > 0 {
				brackD--
			}
			atLineStart = false
			prevSigCh = ']'
			i++
			continue
		}

		if c == '}' {
			if braceD > 0 {
				braceD--
			}
			i++
			atLineStart = false
			prevSigCh = '}'
			if braceD == 0 && parenD == 0 && brackD == 0 {
				if lang == LangC && cNeedsSemi {
					continue
				}
				nxt := skipWSAndComments(s, n, i, lang)
				if nxt < n && s[nxt] == ';' {
					i = consumeLineEnd(s, n, nxt+1)
				} else {
					i = consumeLineEnd(s, n, i)
				}
				kind, label := classifyBraceSpan(s, declStart, i, lang)
				out = pushSpan(out, declStart, i, kind, label)
				inDecl = false
				atLineStart = i > 0 && s[i-1] == '\n'
			}
			continue
		}

		if c == ';' && braceD == 0 && parenD == 0 && brackD == 0 {
			i = consumeLineEnd(s, n, i+1)
			kind, label := classifyBraceSpan(s, declStart, i, lang)
			out = pushSpan(out, declStart, i, kind, label)
			inDecl = false
			atLineStart = i > 0 && s[i-1] == '\n'
			continue
		}

		// Go newline-terminated top-level declarations.
		if lang == LangGo && c == '\n' && braceD == 0 && parenD == 0 && brackD == 0 {
			prev := i
			for prev > declStart && (s[prev-1] == ' ' || s[prev-1] == '\t' || s[prev-1] == '\r') {
				prev--
			}
			endsCont := prev > declStart && (s[prev-1] == '=' || s[prev-1] == ',' || s[prev-1] == '+')
			tp := declStart
			tw, ok := nextWord(s, i, &tp, LangGo)
			isFuncSig := ok && wordEq(tw, "func")
			if !endsCont && !isFuncSig {
				i++
				kind, label := classifyGoSpan(s, declStart, i)
				out = pushSpan(out, declStart, i, kind, label)
				inDecl = false
				atLineStart = true
				continue
			}
		}

		// JS/TS newline-terminated declarations without semicolons.
		if lang == LangJS && c == '\n' && braceD == 0 && parenD == 0 && brackD == 0 {
			prev := i
			for prev > declStart && (s[prev-1] == ' ' || s[prev-1] == '\t' || s[prev-1] == '\r') {
				prev--
			}
			if prev > declStart {
				lc := s[prev-1]
				if lc != ',' && lc != '=' && lc != '+' && lc != '-' && lc != '?' &&
					lc != ':' && lc != '(' && lc != '[' && lc != '{' && lc != '.' && lc != '>' {
					tp := declStart
					if tw, ok := nextWord(s, i, &tp, LangJS); ok &&
						(wordEq(tw, "import") || wordEq(tw, "const") ||
							wordEq(tw, "let") || wordEq(tw, "var") || wordEq(tw, "type")) {
						i++
						kind, label := classifyJSJavaSpan(s, declStart, i, lang)
						out = pushSpan(out, declStart, i, kind, label)
						inDecl = false
						atLineStart = true
						continue
					}
				}
			}
		}

		if c == '=' && braceD == 0 && parenD == 0 && brackD == 0 {
			cSeenEq = true
		}
		if c == '\n' {
			atLineStart = true
		} else if c != ' ' && c != '\t' && c != '\r' {
			atLineStart = false
			prevSigCh = c
		}
		i++
	}

	if inDecl && declStart < n {
		kind, label := classifyBraceSpan(s, declStart, n, lang)
		out = pushSpan(out, declStart, n, kind, label)
	}

	return out
}

func splitPython(s []byte) []span {
	var out []span
	n := len(s)
	i := 0
	parenD := 0
	tripleQ := 0 // 0 = none, 1 = ''', 2 = """
	inDecl := false
	declStart := 0
	lastNonblankEnd := 0
	curKind := "top"
	curLabel := "anon"
	awaitingDef := false

	for i < n {
		lineStart := i
		lineEnd := i
		for lineEnd < n && s[lineEnd] != '\n' {
			lineEnd++
		}
		if lineEnd < n && s[lineEnd] == '\n' {
			lineEnd++
		}

		p := lineStart
		indent := 0
		for p < lineEnd && (s[p] == ' ' || s[p] == '\t') {
			if s[p] == '\t' {
				indent += 4
			} else {
				indent++
			}
			p++
		}
		isBlank := p >= lineEnd || s[p] == '\r' || s[p] == '\n'
		isComment := !isBlank && s[p] == '#'

		if tripleQ == 0 && parenD == 0 && !isBlank && !isComment && indent == 0 {
			isDecorator := s[p] == '@'
			if inDecl && !awaitingDef {
				out = pushSpan(out, declStart, lastNonblankEnd, curKind, curLabel)
				inDecl = false
			}
			if !inDecl {
				inDecl = true
				declStart = lineStart
				curKind = "top"
				curLabel = "anon"
			}
			if isDecorator {
				awaitingDef = true
			} else {
				wp := p
				awaitingDef = false
				if w, ok := nextWord(s, lineEnd, &wp, LangRaw); ok {
					if wordEq(w, "async") {
						w, ok = nextWord(s, lineEnd, &wp, LangRaw)
					}
					if ok && wordEq(w, "def") {
						curKind = "fn"
						if nm, ok := nextWord(s, lineEnd, &wp, LangRaw); ok {
							curLabel = sanitizeLabel(nm)
						}
					} else if ok && wordEq(w, "class") {
						curKind = "class"
						if nm, ok := nextWord(s, lineEnd, &wp, LangRaw); ok {
							curLabel = sanitizeLabel(nm)
						}
					} else if ok && (wordEq(w, "import") || wordEq(w, "from")) {
						curKind = "import"
						if nm, ok := nextWord(s, lineEnd, &wp, LangRaw); ok {
							curLabel = sanitizeLabel(nm)
						}
					} else if ok {
						allUpper := true
						for k := 0; k < len(w); k++ {
							if isASCIILower(w[k]) {
								allUpper = false
								break
							}
						}
						if allUpper {
							curKind = "const"
						} else {
							curKind = "var"
						}
						curLabel = sanitizeLabel(w)
					}
				}
			}
		}

		// Update tripleQ and parenD across line.
		q := lineStart
		for q < lineEnd {
			if tripleQ != 0 {
				var qc byte = '"'
				if tripleQ == 1 {
					qc = '\''
				}
				if s[q] == '\\' && q+1 < lineEnd {
					q += 2
					continue
				}
				if q+2 < lineEnd && s[q] == qc && s[q+1] == qc && s[q+2] == qc {
					tripleQ = 0
					q += 3
					continue
				}
				q++
				continue
			}
			if s[q] == '#' {
				break
			}
			if q+2 < lineEnd && bytes.Equal(s[q:q+3], []byte(`"""`)) {
				tripleQ = 2
				q += 3
				continue
			}
			if q+2 < lineEnd && bytes.Equal(s[q:q+3], []byte(`'''`)) {
				tripleQ = 1
				q += 3
				continue
			}
			if s[q] == '"' || s[q] == '\'' {
				qc := s[q]
				q++
				for q < lineEnd {
					if s[q] == '\\' && q+1 < lineEnd {
						q += 2
						continue
					}
					if s[q] == qc {
						q++
						break
					}
					q++
				}
				continue
			}
			if s[q] == '(' || s[q] == '[' || s[q] == '{' {
				parenD++
			} else if s[q] == ')' || s[q] == ']' || s[q] == '}' {
				if parenD > 0 {
					parenD--
				}
			}
			q++
		}

		if inDecl && !isBlank {
			lastNonblankEnd = lineEnd
		}
		i = lineEnd
	}

	if inDecl && lastNonblankEnd > declStart {
		out = pushSpan(out, declStart, lastNonblankEnd, curKind, curLabel)
	}
	return out
}

func splitRubyElixir(s []byte, lang Lang) []span {
	var out []span
	n := len(s)
	i := 0
	depth := 0
	inDecl := false
	declStart := 0
	curKind := "top"
	curLabel := "anon"

	for i < n {
		ls := i
		le := i
		for le < n && s[le] != '\n' {
			le++
		}
		if le < n && s[le] == '\n' {
			le++
		}

		p := ls
		for p < le && (s[p] == ' ' || s[p] == '\t') {
			p++
		}
		isBlank := p >= le || s[p] == '\r' || s[p] == '\n'
		isComment := !isBlank && s[p] == '#'

		if !isBlank && !isComment {
			wp := p
			fw, hasFW := nextWord(s, le, &wp, LangRaw)
			if !inDecl && depth == 0 {
				inDecl = true
				declStart = ls
				curKind = "top"
				curLabel = "anon"
				if hasFW {
					switch string(fw) {
					case "def", "defp", "defmacro":
						curKind = "fn"
					case "class":
						curKind = "class"
					case "module", "defmodule":
						curKind = "mod"
					case "require", "require_relative", "include", "import", "alias", "use":
						curKind = "import"
					default:
						curLabel = sanitizeLabel(fw)
					}
					if nm, ok := nextWord(s, le, &wp, LangRaw); ok {
						curLabel = sanitizeLabel(nm)
					}
				}
			}

			opened, closed := 0, 0
			q := p
			firstTok := true
			for q < le {
				if s[q] == '#' {
					break
				}
				if s[q] == '"' || s[q] == '\'' {
					qc := s[q]
					q++
					for q < le {
						if s[q] == '\\' && q+1 < le {
							q += 2
							continue
						}
						if s[q] == qc {
							q++
							break
						}
						q++
					}
					firstTok = false
					continue
				}
				if isIdentStart(s[q]) {
					ws := q
					q++
					for q < le && isIdentChar(s[q]) {
						q++
					}
					w := s[ws:q]
					hasColonAfter := q < le && s[q] == ':'
					if lang == LangElixir {
						if wordEq(w, "do") && !hasColonAfter {
							opened++
						} else if wordEq(w, "fn") {
							opened++
						} else if wordEq(w, "end") {
							closed++
						}
					} else {
						if firstTok && (wordEq(w, "def") || wordEq(w, "class") ||
							wordEq(w, "module") || wordEq(w, "if") ||
							wordEq(w, "unless") || wordEq(w, "case") ||
							wordEq(w, "begin") || wordEq(w, "while") ||
							wordEq(w, "until") || wordEq(w, "for")) {
							opened++
						} else if wordEq(w, "do") && !hasColonAfter {
							opened++
						} else if wordEq(w, "end") {
							closed++
						}
					}
					firstTok = false
					continue
				}
				if s[q] != ' ' && s[q] != '\t' {
					firstTok = false
				}
				q++
			}

			depth += opened - closed
			if depth < 0 {
				depth = 0
			}
			if inDecl && depth == 0 {
				out = pushSpan(out, declStart, le, curKind, curLabel)
				inDecl = false
			}
		}

		i = le
	}

	if inDecl && declStart < n {
		out = pushSpan(out, declStart, n, curKind, curLabel)
	}
	return out
}

func splitErlang(s []byte) []span {
	var out []span
	n := len(s)
	i := 0
	parenD, brackD, braceD := 0, 0, 0
	inDecl := false
	declStart := 0

	for i < n {
		c := s[i]
		if !inDecl && (c == ' ' || c == '\t' || c == '\r' || c == '\n') {
			i++
			continue
		}
		if c == '%' {
			for i < n && s[i] != '\n' {
				i++
			}
			continue
		}
		if !inDecl {
			inDecl = true
			declStart = i
		}
		if c == '"' || c == '\'' {
			q := c
			i++
			for i < n {
				if s[i] == '\\' && i+1 < n {
					i += 2
					continue
				}
				if s[i] == q {
					i++
					break
				}
				i++
			}
			continue
		}
		switch c {
		case '(':
			parenD++
		case ')':
			if parenD > 0 {
				parenD--
			}
		case '[':
			brackD++
		case ']':
			if brackD > 0 {
				brackD--
			}
		case '{':
			braceD++
		case '}':
			if braceD > 0 {
				braceD--
			}
		case '.':
			if parenD == 0 && brackD == 0 && braceD == 0 {
				term := i+1 >= n || s[i+1] == ' ' || s[i+1] == '\t' ||
					s[i+1] == '\r' || s[i+1] == '\n' || s[i+1] == '%'
				if term {
					end := consumeLineEnd(s, n, i+1)
					kind, label := "fn", "anon"
					p := declStart
					if p < end && s[p] == '-' {
						p++
						if w, ok := nextWord(s, end, &p, LangRaw); ok {
							switch string(w) {
							case "include", "include_lib", "import":
								kind = "import"
							case "record", "type", "opaque":
								kind = "type"
							default:
								kind = "pp"
							}
							label = sanitizeLabel(w)
						}
					} else {
						if w, ok := nextWord(s, end, &p, LangRaw); ok {
							label = sanitizeLabel(w)
						}
					}
					out = pushSpan(out, declStart, end, kind, label)
					inDecl = false
					i = end
					continue
				}
			}
		}
		i++
	}

	if inDecl && declStart < n {
		out = pushSpan(out, declStart, n, "top", "tail")
	}
	return out
}
