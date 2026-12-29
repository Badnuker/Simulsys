// Package answertext defines the editable Markdown answer contract shared by
// submission validation and evaluation. It does not assess answer quality.
package answertext

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// InlineImages binds the Markdown answer-image: destinations to verified uploads.
// Only the Panel can authorize those references and pin their bytes to a submission.
type Content struct {
	Text         string            `json:"text"`
	InlineImages map[string]string `json:"inline_images,omitempty"`
}

type Rules struct {
	Template          string `json:"answer_template_md"`
	AllowInlineImages *bool  `json:"allow_inline_images"`
	MinWords          *int   `json:"min_words"`
	MaxWords          *int   `json:"max_words"`
}

func (r Rules) ImagesAllowed() bool {
	return r.AllowInlineImages == nil || *r.AllowInlineImages
}

// Issue checks only an attempted online answer. Presence (including a valid
// image with zero words) is distinct from the word limits.
func (r Rules) Issue(words int) string {
	if r.MinWords != nil && words < *r.MinWords {
		return fmt.Sprintf("Answer must contain at least %d words.", *r.MinWords)
	}
	if r.MaxWords != nil && words > *r.MaxWords {
		return fmt.Sprintf("Answer must contain at most %d words.", *r.MaxWords)
	}
	return ""
}

// Keep the exclusions and token boundaries aligned with the live Markdown editor.
const target = `(?:\((?:[^()\n]|\([^()\n]*\))*\)|\[[^\]\n]*\])`

var markup = regexp.MustCompile(`(?im)^[ \t]*(?:\[[^\]\n]+\]:[^\n]*|[0-9]+[.)][ \t]+|` + "`{3,}" + `[^\n]*|~{3,}[^\n]*)` +
	`|!\[[^\]\n]*\]` + target + `|\]` + target + `|<[^>\n]+>|&(?:[a-z]+|#\d+);` +
	`|(?:https?://|ftp://|www\.|mailto:|data:|blob:|(?:^|[\s\p{Z}])\.{0,2}/)[^\s\p{Z}<>]+`)

func tokens(text string) []string {
	plain := markup.ReplaceAllString(text, " ")
	var result []string
	start := -1
	for i, ch := range plain {
		han := unicode.Is(unicode.Han, ch)
		if !han && (unicode.IsLetter(ch) || unicode.IsNumber(ch)) {
			if start < 0 {
				start = i
			}
			continue
		}
		if start >= 0 {
			result = append(result, plain[start:i])
			start = -1
		}
		if han {
			result = append(result, string(ch))
		}
	}
	if start >= 0 {
		result = append(result, plain[start:])
	}
	return result
}

func (r Rules) Count(text string) int {
	if text == "" || text == r.Template {
		return 0
	}
	words := tokens(text)
	if r.Template == "" || len(words) == 0 {
		return len(words)
	}
	base := tokens(r.Template)
	// Whitespace alone may split or join English words. Neither that nor
	// deleting part of a heading is an addition.
	remaining := strings.Join(base, "")
	for _, ch := range strings.Join(words, "") {
		pos := strings.IndexRune(remaining, ch)
		if pos < 0 {
			return addedWords(base, words)
		}
		remaining = remaining[pos+len(string(ch)):]
	}
	return 0
}

// Compute the longest retained subsequence by tracking the earliest template
// position ending a match of each length. Visit equal positions backwards so a
// single answer word cannot match twice. Mirror this in subjectiveAnswer.ts.
func addedWords(base, words []string) int {
	for len(base) > 0 && len(words) > 0 && base[0] == words[0] {
		base, words = base[1:], words[1:]
	}
	for len(base) > 0 && len(words) > 0 && base[len(base)-1] == words[len(words)-1] {
		base, words = base[:len(base)-1], words[:len(words)-1]
	}
	if len(base) == 0 || len(words) == 0 {
		return len(words)
	}
	positions := make(map[string][]int)
	for i, word := range base {
		positions[word] = append(positions[word], i)
	}
	// Dense repetition can produce quadratically many pairs. For large diffs
	// pair repeated occurrences in order instead, still rejecting crossings.
	const maxPairs = 250_000
	pairs := 0
	for _, word := range words {
		pairs += len(positions[word])
		if pairs > maxPairs {
			break
		}
	}
	var ends []int
	for _, word := range words {
		matches := positions[word]
		if pairs > maxPairs && len(matches) > 0 {
			positions[word] = matches[1:]
			matches = matches[:1]
		}
		for _, pos := range slices.Backward(matches) {
			i, _ := slices.BinarySearch(ends, pos)
			if i == len(ends) {
				ends = append(ends, pos)
			} else {
				ends[i] = pos
			}
		}
	}
	return len(words) - len(ends)
}
