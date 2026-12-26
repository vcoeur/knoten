package vault

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vcoeur/knoten/internal/notes"
	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

const (
	noteExtension = ".md"
	// longestStem leaves room for a suffix and an extension in the 143 bytes that some encrypted file systems allow.
	longestStem = 110
	// longestAttachmentName is what follows the hash of an attachment, which takes 65 bytes with its space.
	longestAttachmentName = 78
)

// reservedNames cannot be used on Windows, whatever the extension.
var reservedNames = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|com[0-9¹²³]|lpt[0-9¹²³])$`)

// safeName makes a name that Linux, macOS and Windows accept, and that cannot lead to another folder.
func safeName(text string, longest int) string {
	name := strings.Map(func(character rune) rune {
		if unicode.IsControl(character) || character == utf8.RuneError || strings.ContainsRune(`<>:"/\|?*`, character) {
			return '-'
		}
		return character
	}, norm.NFC.String(text))
	name = cut(name, longest)
	name = strings.TrimRight(strings.TrimSpace(name), ". ") // Windows drops them.
	if name == "" || name[0] == '.' {
		name = "_" + name
	}
	beforeDot, afterDot, hasDot := strings.Cut(name, ".")
	if reservedNames.MatchString(strings.TrimSpace(beforeDot)) {
		name = beforeDot + "_"
		if hasDot {
			name += "." + afterDot
		}
	}
	return name
}

// noteFileNames gives the names that the file of a note can have, best first. Only the title and the id count, so the name
// stays the same from one export to the next.
func noteFileNames(title, id string) []string {
	stem := safeName(title, longestStem)
	hash := sha256.Sum256([]byte(id))
	suffix := hex.EncodeToString(hash[:])
	return []string{
		stem + noteExtension,
		stem + " (" + suffix[:8] + ")" + noteExtension,
		stem + " (" + suffix[:16] + ")" + noteExtension,
	}
}

// attachmentFileName starts with the whole hash, so that the text attachment:<hash> in a note is enough to find the file.
func attachmentFileName(hash, name string) string {
	extension := path.Ext(name)
	if len(extension) > 20 {
		extension = ""
	}
	stem := safeName(strings.TrimSuffix(name, extension), longestAttachmentName-len(extension))
	return hash + " " + safeName(stem+extension, longestAttachmentName)
}

// nameKey is equal for names that some file system takes for the same one. It can also be equal for others, which only gives
// one of them a longer name.
func nameKey(name string) string {
	visible := strings.Map(func(character rune) rune {
		if unicode.In(character, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point) {
			return -1
		}
		return character
	}, norm.NFKC.String(name))
	return norm.NFKC.String(cases.Fold().String(strings.ToUpper(visible)))
}

// foldTitle is equal for titles that lead to the same note.
func foldTitle(title string) string {
	return norm.NFC.String(cases.Fold().String(norm.NFD.String(strings.TrimSpace(title))))
}

// cut keeps at most the first bytes of a text, and no half character.
func cut(text string, longest int) string {
	if len(text) <= longest {
		return text
	}
	return strings.ToValidUTF8(text[:longest], "")
}

// longestTitle is short enough for every title: the form that internal/notes compares can be up to three times as long.
const longestTitle = notes.MaxNameSize / 3

// repairTitle removes what a title cannot have.
func repairTitle(title string) string {
	title = strings.Map(func(character rune) rune {
		switch {
		case unicode.IsControl(character) || character == '\u2028' || character == '\u2029':
			return ' '
		case character == '#' || character == '|' || character == '\\' || character == '/' || character == utf8.RuneError:
			return '-'
		case character == '[':
			return '('
		case character == ']':
			return ')'
		}
		return character
	}, title)
	return cmp.Or(strings.TrimSpace(cut(title, longestTitle)), "Untitled")
}

// withSuffix adds a suffix in brackets to a title, and shortens the title only if both together are too long.
func withSuffix(title, suffix string) string {
	suffix = " (" + suffix + ")"
	if max(len(title+suffix), len(foldTitle(title+suffix))) > notes.MaxNameSize {
		title = repairTitle(cut(title, longestTitle-len(suffix)))
	}
	return title + suffix
}

// attachmentName replaces what internal/notes refuses in the name of an attachment.
func attachmentName(name string) string {
	name = strings.Map(func(character rune) rune {
		if unicode.IsControl(character) || character == '/' || character == '\\' || character == utf8.RuneError {
			return '-'
		}
		return character
	}, name)
	if len(name) > notes.MaxNameSize {
		extension := path.Ext(name)
		if len(extension) > 20 {
			extension = ""
		}
		name = cut(name, notes.MaxNameSize-len(extension)) + extension
	}
	if name == "" || name == "." || name == ".." {
		return "_" + name
	}
	return name
}
