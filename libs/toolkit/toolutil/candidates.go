package toolutil

import (
	"fmt"
	"sort"
	"strings"

	"emperror.dev/errors"
)

// MaxCandidates is the maximum number of close candidates an actionable
// "not found" error lists. Keeping the list short keeps the error readable and
// avoids flooding the model context with near-duplicates.
const MaxCandidates = 20

// minPrefixLength is the shortest common prefix that counts as a resemblance.
// Shorter prefixes (e.g. a single letter) match too many unrelated names.
const minPrefixLength = 4

// minScoredNameLength is the shortest requested name for which containment
// and prefix matching apply. A one- or two-character request ("a", "db")
// would be contained in almost every resource name, filling the candidate
// list with noise exactly when the agent needs a real hint.
const minScoredNameLength = 3

// CloseMatches returns the values of known that resemble name, best match
// first, at most limit entries (MaxCandidates when limit is zero or larger).
//
// Matching is case-insensitive and tolerates the mistakes an agent or a user
// can make when reusing an identifier: one value containing the other, a shared
// leading run of characters, or a small edit distance (including transposed
// letters, e.g. "ngnix" vs "nginx"). Exact matches rank first.
func CloseMatches(name string, known []string, limit int) []string {
	if limit <= 0 || limit > MaxCandidates {
		limit = MaxCandidates
	}

	requested := strings.ToLower(strings.TrimSpace(name))
	if requested == "" {
		return nil
	}

	type scored struct {
		value string
		score int
	}
	matches := make([]scored, 0, len(known))
	seen := make(map[string]struct{}, len(known))
	for _, candidate := range known {
		value := strings.TrimSpace(candidate)
		if value == "" {
			continue
		}
		key := strings.ToLower(value)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}

		if score := candidateScore(requested, key); score > 0 {
			matches = append(matches, scored{value: value, score: score})
		}
	}

	sort.SliceStable(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		if len(matches[i].value) != len(matches[j].value) {
			return len(matches[i].value) < len(matches[j].value)
		}
		return matches[i].value < matches[j].value
	})

	if len(matches) == 0 {
		return nil
	}
	if len(matches) > limit {
		matches = matches[:limit]
	}
	result := make([]string, 0, len(matches))
	for _, match := range matches {
		result = append(result, match.value)
	}
	return result
}

// NotFoundWithCandidatesError returns a consistent "not found" error that an
// agent can act on. When candidates is non-empty it lists them; otherwise it
// reports what searched covered. nextStep tells the agent how to recover
// (retry with a candidate, list the resources, or ask the user).
//
// scope is appended verbatim after the requested name and should include its
// leading space (e.g. ` in namespace "default"`).
func NotFoundWithCandidatesError(kind, name, scope string, candidates []string, searched, nextStep string) error {
	message := fmt.Sprintf("%s %q not found%s.", kind, name, scope)
	if len(candidates) > 0 {
		if len(candidates) > MaxCandidates {
			candidates = candidates[:MaxCandidates]
		}
		message += fmt.Sprintf(" Close matches: %s.", strings.Join(candidates, ", "))
	} else if searched != "" {
		message += " " + searched
	}
	if nextStep != "" {
		message += " " + nextStep
	}
	return errors.New(message)
}

// candidateScore ranks a candidate against the requested name. It returns zero
// when the strings do not resemble each other at all.
func candidateScore(requested, candidate string) int {
	if requested == candidate {
		return 1000
	}

	requestedRunes := []rune(requested)
	candidateRunes := []rune(candidate)

	score := 0
	if len(requestedRunes) >= minScoredNameLength {
		if strings.Contains(candidate, requested) || strings.Contains(requested, candidate) {
			// Prefer the candidate closest in length: "nginx" over "nginx-prod".
			score = 800 - abs(len(candidate)-len(requested))
			if score < 700 {
				score = 700
			}
		}

		prefix := commonPrefixLength(requestedRunes, candidateRunes)
		minPrefix := min(minPrefixLength, len(requestedRunes), len(candidateRunes))
		if minPrefix > 0 && prefix >= minPrefix {
			if candidatePrefixScore := 600 + prefix*10; candidatePrefixScore > score {
				score = candidatePrefixScore
			}
		}
	}

	if distance := editDistance(requestedRunes, candidateRunes); distance <= maxTypoDistance(requestedRunes) {
		if candidateDistanceScore := 700 - distance*100; candidateDistanceScore > score {
			score = candidateDistanceScore
		}
	}

	return score
}

// commonPrefixLength returns the number of leading runes shared by a and b.
func commonPrefixLength(a, b []rune) int {
	limit := min(len(a), len(b))
	for i := 0; i < limit; i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return limit
}

// maxTypoDistance is the edit distance tolerated for a requested name. Short
// names allow no typo (they would match too much); long names allow up to
// three edits.
func maxTypoDistance(name []rune) int {
	switch length := len(name); {
	case length <= 3:
		return 0
	case length <= 6:
		return 1
	case length <= 12:
		return 2
	default:
		return 3
	}
}

// editDistance computes the optimal-string-alignment distance between a and b:
// insertions, deletions, substitutions, and transpositions of adjacent runes
// each cost one.
func editDistance(a, b []rune) int {
	rows := len(a) + 1
	cols := len(b) + 1
	distances := make([][]int, rows)
	for i := range distances {
		distances[i] = make([]int, cols)
	}
	for i := 0; i < rows; i++ {
		distances[i][0] = i
	}
	for j := 0; j < cols; j++ {
		distances[0][j] = j
	}

	for i := 1; i < rows; i++ {
		for j := 1; j < cols; j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			distances[i][j] = min(
				distances[i-1][j]+1,
				distances[i][j-1]+1,
				distances[i-1][j-1]+cost,
			)
			if i > 1 && j > 1 && a[i-1] == b[j-2] && a[i-2] == b[j-1] {
				distances[i][j] = min(distances[i][j], distances[i-2][j-2]+1)
			}
		}
	}
	return distances[rows-1][cols-1]
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
