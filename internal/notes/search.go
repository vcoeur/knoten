package notes

import (
	"context"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

const (
	ownerSearchTable = "search_owner"
	agentSearchTable = "search_agents"
)

// excerptTime is how long one search looks for words in the bodies that it found. That takes seconds for a large one. Only tests
// change it.
var excerptTime = time.Second

// searchDocument is a note as search sees it: folded, so that "Cœur" is found by "coeur".
type searchDocument struct {
	title, aliases, body string
}

func (d *searchDocument) equal(other *searchDocument) bool {
	return d == other || d != nil && other != nil && *d == *other
}

// fold writes text in the form that search compares: lowercase, without accents, œ as oe, æ as ae, ß as ss.
// Each character is folded by itself, so a word can be folded alone and compared with a folded text.
func fold(text string) string {
	var folded strings.Builder
	folded.Grow(len(text))
	for _, r := range text {
		if r < utf8.RuneSelf {
			folded.WriteRune(unicode.ToLower(r))
			continue
		}
		for _, part := range norm.NFD.String(string(unicode.ToLower(r))) {
			switch {
			case unicode.Is(unicode.Mn, part): // An accent.
			case part == 'œ':
				folded.WriteString("oe")
			case part == 'æ':
				folded.WriteString("ae")
			case part == 'ß':
				folded.WriteString("ss")
			case part == 'ς': // The form of σ at the end of a word.
				folded.WriteRune('σ')
			default:
				folded.WriteRune(part)
			}
		}
	}
	return folded.String()
}

// isWordRune tells the characters that make words, as the search table does, plus the accents that fold removes.
func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.Is(unicode.Co, r) || unicode.Is(unicode.Mn, r)
}

func splitWords(text string) []string {
	return strings.FieldsFunc(text, func(r rune) bool { return !isWordRune(r) })
}

// term is one or more words that must follow each other.
type term struct {
	words    []string
	isPrefix bool // The last word may be the start of a longer one.
}

// parseQuery reads what a user typed. It never fails: whatever is not a word or a pair of quotes is ignored.
func parseQuery(query string) []term {
	// For each word of the query, SQLite can hold every place of that word in one note in memory. More words than this narrow
	// nothing down.
	wordsLeft := 16
	query = query[:min(len(query), MaxNameSize)]
	var terms []term
	add := func(text string, isPrefix bool) {
		words := splitWords(fold(text))
		if len(words) > wordsLeft {
			words, isPrefix = words[:wordsLeft], false
		}
		isRepeated := slices.ContainsFunc(terms, func(earlier term) bool { return slices.Equal(earlier.words, words) })
		if len(words) > 0 && !isRepeated {
			terms = append(terms, term{words, isPrefix})
			wordsLeft -= len(words)
		}
	}
	parts := strings.Split(query, `"`)
	for position, part := range parts {
		isPhrase := position%2 == 1 && position < len(parts)-1 // The last quote may have no partner.
		if isPhrase {
			add(part, false)
			continue
		}
		words := strings.Fields(part)
		for index, word := range words {
			isLast := position == len(parts)-1 && index == len(words)-1
			add(word, isLast)
		}
	}
	// One letter starts so many words that the search would be slow and useless.
	if len(terms) == 1 && len(terms[0].words) == 1 && utf8.RuneCountInString(terms[0].words[0]) == 1 {
		terms[0].isPrefix = false
	}
	return terms
}

// expression writes the terms in the language of the search table. Words hold only letters and digits, and are
// quoted, so nothing in them can be taken for an operator.
func expression(terms []term) string {
	var parts []string
	for _, term := range terms {
		part := `"` + strings.Join(term.words, " ") + `"`
		if term.isPrefix {
			part += " *"
		}
		parts = append(parts, part)
	}
	return strings.Join(parts, " AND ")
}

// SearchResult is a note that matches a search.
type SearchResult struct {
	Summary
	// Excerpt is a part of the body as written, around the first word that matches. It is the start of the body if no word
	// matches there, or if the search has already spent excerptTime on looking.
	Excerpt string
}

// SearchResults is a page of a search.
type SearchResults struct {
	Results []SearchResult
	// Total counts every note that matches, on all pages.
	Total int
}

// Search finds the live notes that have every word of the query in their title, aliases or body, whatever the case
// and accents. The last word may be incomplete, except when the query is a single letter. Words between double
// quotes must follow each other. A query without any word finds nothing.
//
// The note whose title is the query comes first, then the notes with every word in the title, then those with every word
// in the title or the aliases, then the others. In each group, the last changed comes first. It can return ErrTooSlow.
func (n *Notebook) Search(ctx context.Context, viewer Viewer, query string, filter Filter, page Page) (SearchResults, error) {
	found := SearchResults{Results: []SearchResult{}}
	query = query[:min(len(query), MaxNameSize)]
	terms := parseQuery(query)
	table := agentSearchTable
	if viewer.isOwner() {
		table = ownerSearchTable
	}
	filterCondition, filterArguments, err := filter.condition(viewer)
	if err != nil {
		return found, err
	}
	limit, offset := page.limitAndOffset()
	err = n.readBriefly(ctx, viewer, func(s *session) error {
		if len(terms) == 0 {
			return nil
		}
		// Never rank with bm25: it lists every place of every word in memory, so one note can use all that SQLite has.
		matching := `n.number IN (SELECT rowid FROM ` + table + ` WHERE ` + table + ` MATCH ?)`
		everywhere := expression(terms)
		arguments := append([]any{everywhere}, filterArguments...)
		arguments = append(arguments, titleKey(strings.TrimSpace(query)), `{title} : (`+everywhere+`)`, `{title aliases} : (`+everywhere+`)`)
		numbers, err := queryAll(s, func(row scanner) (number int64, err error) {
			err = row.Scan(&number)
			return number, err
		}, `SELECT n.number FROM notes n
			WHERE `+matching+` AND n.deleted_at IS NULL AND `+viewer.sees("n")+filterCondition+`
			ORDER BY n.title_key = ? DESC, `+matching+` DESC, `+matching+` DESC, n.updated_at DESC, n.id DESC`, arguments...)
		if err != nil {
			return err
		}
		found.Total = len(numbers)
		until := time.Now().Add(excerptTime)
		for _, number := range numbers[min(offset, len(numbers)):min(offset+limit, len(numbers))] {
			var result SearchResult
			var body string
			result.Summary, err = scanSummary(s.queryRow(`SELECT `+summaryColumns+`, n.body FROM notes n WHERE n.number = ?`, number), &body)
			if err != nil {
				return err
			}
			result.Excerpt = excerpt(body, terms, until)
			found.Results = append(found.Results, result)
		}
		return nil
	})
	return found, err
}

// excerpt cuts a readable part out of a body, unchanged.
func excerpt(body string, terms []term, until time.Time) string {
	const before, length = 60, 200 // In characters.
	match := firstMatch(body, terms, until)
	start := match
	for range before {
		_, size := utf8.DecodeLastRuneInString(body[:start])
		start -= size
	}
	if start > 0 { // Begin after a space rather than in the middle of a word.
		start += max(strings.IndexFunc(body[start:match], unicode.IsSpace), 0)
	}
	end := start
	for range length {
		_, size := utf8.DecodeRuneInString(body[end:])
		end += size
	}
	if end < len(body) { // Nor end in the middle of one.
		if space := strings.LastIndexFunc(body[match:end], unicode.IsSpace); space > 0 {
			end = match + space
		}
	}
	return strings.TrimSpace(body[start:end])
}

// firstMatch returns where the first word of the body that belongs to a term starts, or 0 if there is none, or none was found
// until then.
func firstMatch(body string, terms []term, until time.Time) int {
	matches := func(word string) bool {
		return slices.ContainsFunc(terms, func(wanted term) bool {
			last := len(wanted.words) - 1
			return slices.Contains(wanted.words, word) || wanted.isPrefix && strings.HasPrefix(word, wanted.words[last])
		})
	}
	wordStart := -1
	for position, r := range body {
		switch {
		case isWordRune(r) && wordStart < 0:
			wordStart = position
		case !isWordRune(r) && wordStart >= 0:
			if time.Now().After(until) {
				return 0
			}
			if matches(fold(body[wordStart:position])) {
				return wordStart
			}
			wordStart = -1
		}
	}
	if wordStart >= 0 && matches(fold(body[wordStart:])) {
		return wordStart
	}
	return 0
}
