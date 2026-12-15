// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/text/unicode/norm"
)

// GSM7 is the basic GSM 03.38 alphabet plus its extension table. Text that stays inside it
// fits 160 characters per SMS segment instead of 70.
var GSM7 = func() map[rune]bool {
	set := map[rune]bool{}
	for _, r := range "\n\r !\"#$%&'()*+,-./0123456789:;<=>?@ABCDEFGHIJKLMNOPQRSTUVWXYZ[\\]^_" +
		"abcdefghijklmnopqrstuvwxyz{|}~¡£¤¥§¿ÄÅÆÇÉ" +
		"ÑÖØÜßàäåæèéìñòöø" +
		"ùüΓΔΘΛΞΠΣΦΨΩ€" {
		set[r] = true
	}
	return set
}()

var replacements = map[rune]string{
	'‘': "'", '’': "'", '‚': "'", '′': "'",
	'“': "\"", '”': "\"", '„': "\"", '″': "\"",
	'–': "-", '—': "-", '‐': "-", '‑': "-", '−': "-",
	'…': "...", '•': "-", '·': "-",
	' ': " ", ' ': " ", ' ': " ",
	'×': "x", '÷': "/", '→': "->", '←': "<-",
	'≈': "~", '≤': "<=", '≥': ">=", '°': " deg",
	'©': "(c)", '®': "(R)", '™': "TM",
}

// GSMClean maps text onto the GSM-7 alphabet: fix quotes and dashes, strip accents and emoji,
// and collapse whitespace to single spaces.
func GSMClean(text string) string {
	var b strings.Builder
	for _, r := range text {
		switch {
		case GSM7[r]:
			b.WriteRune(r)
		case replacements[r] != "":
			b.WriteString(replacements[r])
		default: // e.g. "ï" -> "i"; emoji and other symbols are dropped
			for _, c := range norm.NFKD.String(string(r)) {
				if GSM7[c] {
					b.WriteRune(c)
				}
			}
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

// Shorten cleans an answer and cuts it to limit characters (runes), ending in "...".
func Shorten(text string, limit int) string {
	r := []rune(GSMClean(text))
	if len(r) <= limit {
		return string(r)
	}
	return strings.TrimRightFunc(string(r[:limit-3]), unicode.IsSpace) + "..."
}

// cut finds a split point at or before size: prefer a sentence end, then a space.
func cut(text []rune, size int) int {
	if len(text) <= size {
		return len(text)
	}
	window := string(text[:size+1])
	for _, sep := range []string{". ", "? ", "! "} {
		if i := runeIndex(window, strings.LastIndex(window, sep)); i >= size/2 {
			return i + 1
		}
	}
	if i := runeIndex(window, strings.LastIndex(window, " ")); i > 0 {
		return i
	}
	return size
}

// runeIndex converts a byte offset from strings.LastIndex into a rune offset (-1 stays -1).
func runeIndex(s string, byteIndex int) int {
	if byteIndex < 0 {
		return -1
	}
	return len([]rune(s[:byteIndex]))
}

// SplitParts splits a cleaned answer into SMS-sized parts on sentence or word boundaries,
// labels them (n/N) and ends each with the answer's tag.
func SplitParts(text string, size int, tag string) ([]string, error) {
	suffix := ""
	if tag != "" {
		suffix = " #" + tag
	}
	runes := []rune(text)
	room := max(labelRoom, len(" (/, text MORE)")+2*len(strconv.Itoa(len(runes))))
	size -= len([]rune(suffix))
	if len(runes) <= size-labelRoom {
		if len(runes) == 0 {
			return nil, nil
		}
		return []string{text + suffix}, nil
	}
	size -= room
	if size < 1 {
		return nil, fmt.Errorf("MAX_REPLY_CHARS leaves no room for a multipart answer")
	}
	var parts []string
	for len(runes) > 0 {
		n := cut(runes, size)
		parts = append(parts, strings.TrimSpace(string(runes[:n])))
		runes = []rune(strings.TrimSpace(string(runes[n:])))
	}
	total := len(parts)
	for i, p := range parts {
		if i+1 < total {
			parts[i] = fmt.Sprintf("%s (%d/%d, text MORE)%s", p, i+1, total, suffix)
		} else {
			parts[i] = fmt.Sprintf("%s (%d/%d)%s", p, i+1, total, suffix)
		}
	}
	return parts, nil
}

var tagPattern = regexp.MustCompile(`(?s)^#([0-9]+)(?:\s+(.*))?$`)

// moreTagLast matches a continue word written before the tag ("MORE #12", "AI 4821 next #12."), optionally after
// a trigger word and PIN.
var moreTagLast = regexp.MustCompile(`(?i)^((?:\S+\s+(?:[0-9]+\s+)?)?)(more|next|continue)[.!]*\s+#([0-9]+)[.!]*$`)

// TagFirst rewrites "MORE #12" as "#12 MORE", the order the rest of the parser expects. Replies end in
// "(1/3, text MORE) #12", so people naturally type the tag last.
func TagFirst(text string) string {
	t := strings.TrimSpace(text)
	if m := moreTagLast.FindStringSubmatch(t); m != nil {
		return m[1] + "#" + m[3] + " " + m[2]
	}
	return text
}

// TaggedQuestion splits "#12 follow-up" into ("12", "follow-up"); other text comes back unchanged.
func TaggedQuestion(text string) (string, string) {
	m := tagPattern.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return "", text
	}
	return m[1], m[2]
}

// Transcript is the plain-text prompt for CLI backends that take a single message.
func Transcript(history [][2]string, question string) string {
	var lines []string
	if len(history) > 0 {
		lines = append(lines, "Earlier in this SMS conversation:")
		for _, turn := range history {
			lines = append(lines, "User: "+turn[0], "You: "+turn[1])
		}
		lines = append(lines, "")
	}
	lines = append(lines, "User: "+question)
	return strings.Join(lines, "\n")
}
