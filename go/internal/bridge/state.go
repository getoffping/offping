// SPDX-License-Identifier: PolyForm-Noncommercial-1.0.0
// Copyright (c) 2026 vjkumar7797. Free for non-commercial use; see LICENSE.

package bridge

import (
	"encoding/json"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// The state file (conversations.json) is shared with bridge.py, so its layout is fixed:
//
//	"<number>|<trigger>"  -> Conversation  (short memory per sender and AI)
//	"<number>|tags"       -> TagArchive    (last 50 tagged answers per sender)
//	"_gateway_watchdog"   -> Incident      (an open gateway outage)
//
// Unknown keys are kept as they are.

// Conversation is one sender's short memory with one AI.
type Conversation struct {
	Updated float64     `json:"updated"`
	Turns   [][2]string `json:"turns"`
	Tag     string      `json:"tag,omitempty"`
	Pending []string    `json:"pending,omitempty"` // only in state written by older bridges
}

// TaggedAnswer is an answer a sender can refer back to as #N.
type TaggedAnswer struct {
	Trigger  string   `json:"trigger"`
	Q        string   `json:"q"`
	A        string   `json:"a"`
	Parts    []string `json:"parts"`
	NextPart int      `json:"next_part"`
}

// TagArchive numbers a sender's answers.
type TagArchive struct {
	NextTag int                      `json:"next_tag"`
	Answers map[string]*TaggedAnswer `json:"answers"`
}

// Incident is an open gateway outage.
type Incident struct {
	Since   float64 `json:"since"`
	Alerted bool    `json:"alerted"`
}

const watchdogKey = "_gateway_watchdog"

// State is the whole state file.
type State struct {
	Convs    map[string]*Conversation
	Tags     map[string]*TagArchive
	Incident *Incident
	other    map[string]json.RawMessage
}

func NewState() *State {
	return &State{Convs: map[string]*Conversation{}, Tags: map[string]*TagArchive{},
		other: map[string]json.RawMessage{}}
}

func (s *State) UnmarshalJSON(data []byte) error {
	raw := map[string]json.RawMessage{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*s = *NewState()
	for key, value := range raw {
		var err error
		switch {
		case key == watchdogKey:
			err = json.Unmarshal(value, &s.Incident)
		case strings.HasSuffix(key, "|tags"):
			archive := &TagArchive{}
			if err = json.Unmarshal(value, archive); err == nil {
				if archive.Answers == nil {
					archive.Answers = map[string]*TaggedAnswer{}
				}
				s.Tags[strings.TrimSuffix(key, "|tags")] = archive
			}
		case strings.Contains(key, "|"):
			conv := &Conversation{}
			if err = json.Unmarshal(value, conv); err == nil {
				s.Convs[key] = conv
			}
		default:
			s.other[key] = value
		}
		if err != nil {
			s.other[key] = value // keep what we don't understand rather than lose it
		}
	}
	return nil
}

func (s *State) MarshalJSON() ([]byte, error) {
	out := map[string]any{}
	for k, v := range s.other {
		out[k] = v
	}
	for k, v := range s.Convs {
		out[k] = v
	}
	for number, v := range s.Tags {
		out[number+"|tags"] = v
	}
	if s.Incident != nil {
		out[watchdogKey] = s.Incident
	}
	return json.Marshal(out)
}

// LoadState reads the state file; a missing or broken file gives an empty state.
func LoadState(path string) *State {
	s := NewState()
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, s) != nil {
		return NewState()
	}
	return s
}

// saveJSON writes atomically and never world-readable.
func saveJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ---------------------------------------------------------------- offline answer cache

type cacheEntry struct {
	Q string `json:"q"`
	A string `json:"a"`
}

var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields("a an the is are was what why how of to in on for and or do does i me my " +
		"you it be can please tell") {
		stopWords[w] = true
	}
}

func words(text string) map[string]bool {
	var b strings.Builder
	for _, r := range text {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteString(strings.ToLower(string(r)))
		} else {
			b.WriteRune(' ')
		}
	}
	set := map[string]bool{}
	for _, w := range strings.Fields(b.String()) {
		if !stopWords[w] {
			set[w] = true
		}
	}
	return set
}

func (b *Bridge) loadCache() []cacheEntry {
	var cache []cacheEntry
	data, err := os.ReadFile(b.cfg.CacheFile)
	if err != nil || json.Unmarshal(data, &cache) != nil {
		return nil
	}
	return cache
}

func (b *Bridge) remember(question, answer string) {
	var cache []cacheEntry
	for _, e := range b.loadCache() {
		if strings.ToLower(e.Q) != strings.ToLower(question) {
			cache = append(cache, e)
		}
	}
	cache = append(cache, cacheEntry{question, answer})
	if len(cache) > b.cfg.CacheSize {
		cache = cache[len(cache)-b.cfg.CacheSize:]
	}
	if err := saveJSON(b.cfg.CacheFile, cache); err != nil {
		b.log.Printf("cache: could not save: %v", err)
	}
}

// cachedAnswer is the closest earlier answer (Jaccard similarity of question words), or "".
func (b *Bridge) cachedAnswer(question string) string {
	want := words(question)
	if len(want) == 0 {
		return ""
	}
	best, bestScore := "", 0.0
	for _, e := range b.loadCache() {
		have := words(e.Q)
		if len(have) == 0 {
			continue
		}
		both, either := 0, len(have)
		for w := range want {
			if have[w] {
				both++
			} else {
				either++
			}
		}
		if score := float64(both) / float64(either); score > bestScore {
			best, bestScore = e.A, score
		}
	}
	if best != "" && bestScore >= b.cfg.CacheMinSimilarity {
		return best
	}
	return ""
}

// ---------------------------------------------------------------- conversations and tags

func (b *Bridge) history(key string) [][2]string {
	conv := b.state.Convs[key]
	if conv == nil || b.now()-conv.Updated > b.cfg.ContextIdleMinutes*60 {
		return nil
	}
	return conv.Turns
}

// addTurn records an answer, tags it, and returns its first SMS part.
func (b *Bridge) addTurn(number, trigger, question, answer string, offline bool) (string, error) {
	key := number + "|" + trigger
	archive := b.state.Tags[number]
	if archive == nil {
		archive = &TagArchive{NextTag: 1, Answers: map[string]*TaggedAnswer{}}
		b.state.Tags[number] = archive
	}
	tag := strconv.Itoa(archive.NextTag)
	text := answer
	if offline {
		text = "(offline answer) " + answer
	}
	parts, err := SplitParts(text, b.cfg.MaxChars, tag)
	if err != nil {
		return "", err
	}
	if len(parts) == 0 {
		return "", errEmptyAnswer
	}
	archive.Answers[tag] = &TaggedAnswer{Trigger: trigger, Q: question, A: answer, Parts: parts, NextPart: 1}
	archive.NextTag++
	for len(archive.Answers) > tagLimit { // tags count up, so the smallest is the oldest
		delete(archive.Answers, oldestTag(archive.Answers))
	}
	turns := append(append([][2]string{}, b.history(key)...), [2]string{question, answer})
	if len(turns) > b.cfg.ContextTurns {
		turns = turns[len(turns)-b.cfg.ContextTurns:]
	}
	b.state.Convs[key] = &Conversation{Updated: b.now(), Turns: turns, Tag: tag}
	b.saveState()
	return parts[0], nil
}

func oldestTag(answers map[string]*TaggedAnswer) string {
	tags := make([]string, 0, len(answers))
	for t := range answers {
		tags = append(tags, t)
	}
	sort.Slice(tags, func(i, j int) bool {
		a, _ := strconv.Atoi(tags[i])
		c, _ := strconv.Atoi(tags[j])
		return a < c
	})
	return tags[0]
}

// pendingAnswer is a long answer with parts still to send: a tagged answer, or a
// conversation saved by an older bridge with a plain "pending" list.
type pendingAnswer struct {
	tagged *TaggedAnswer
	legacy *Conversation
}

// latestPending finds the most recent conversation with unsent parts.
func (b *Bridge) latestPending(number, trigger string) *pendingAnswer {
	triggers := Triggers
	if trigger != "" {
		triggers = []string{trigger}
	}
	var best *pendingAnswer
	bestTime := 0.0
	for _, t := range triggers {
		conv := b.state.Convs[number+"|"+t]
		if conv == nil {
			continue
		}
		var found *pendingAnswer
		if tagged := b.senderTags(number)[conv.Tag]; tagged != nil && tagged.NextPart < len(tagged.Parts) {
			found = &pendingAnswer{tagged: tagged}
		} else if len(conv.Pending) > 0 {
			found = &pendingAnswer{legacy: conv}
		}
		if found != nil && (best == nil || conv.Updated > bestTime) {
			best, bestTime = found, conv.Updated
		}
	}
	return best
}

func (b *Bridge) senderTags(number string) map[string]*TaggedAnswer {
	if archive := b.state.Tags[number]; archive != nil {
		return archive.Answers
	}
	return nil
}

func (b *Bridge) saveState() {
	if err := saveJSON(b.cfg.StateFile, b.state); err != nil {
		b.log.Printf("state: could not save: %v", err)
	}
}
