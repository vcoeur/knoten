package exchange

import (
	"fmt"

	"github.com/vcoeur/knoten/internal/notes"
)

const (
	// timesEscaped is how many bytes JSON can need for one byte of a text.
	timesEscaped = 6
	// mostNested is for the lists and objects around a value. In a long field, only the JSON reader limits them.
	mostNested = 10
)

// LongFields are the fields of a request that can hold more than a title. Every other name and value of the request must be short, so an
// answer or a message can repeat it. A type of request without a method LongFields has none.
type LongFields struct {
	// Level is how many lists and objects are around these fields: 1 for those of the request, 3 for those of the items of its lists.
	Level int
	// Most says how many bytes the names and values in a field can have together, before JSON escapes them.
	Most map[string]int
}

// CheckShape refuses a JSON text that could need much more memory than its size once it is read, or that has a long text where none
// belongs. It needs no memory itself and comes before everything else. It returns about how many values and names the text has, lists and
// objects included. A text that is not JSON can pass: Parse refuses it.
//
// A long field must be written exactly as it is declared. With an escape in its name or other capital letters, it is like any other.
func CheckShape[Request any](encoded []byte, mostValues int) (values int, err error) {
	var request Request
	var long LongFields
	if declared, hasLong := any(request).(interface{ LongFields() LongFields }); hasLong {
		long = declared.LongFields()
	}
	return checkShape(encoded, long, mostValues)
}

func checkShape(encoded []byte, long LongFields, mostValues int) (values int, err error) {
	const longest = timesEscaped * notes.MaxNameSize
	depth, isLong, left := 0, false, 0 // left is what the long field around this place can still have.
	for position := 0; position < len(encoded); {
		start := position
		switch encoded[position] {
		case ' ', '\t', '\r', '\n':
			position++
			continue
		case '{', '[':
			depth++
			values++
			position++
		case '}', ']':
			depth--
			position++
		case ',':
			isLong = isLong && depth > long.Level
			values++
			position++
		case ':':
			values++
			position++
		default:
			position = endOfToken(encoded, start)
			isNumber := encoded[start] != '"'
			switch size := position - start; {
			case isLong && !(isNumber && depth == long.Level): // The JSON reader repeats a number that stands in place of a text.
				if left -= size; left < 0 {
					return values, fmt.Errorf("%w: a long field of the body has too many bytes, counted up to byte %d", notes.ErrTooLong, position)
				}
			case size > longest+len(`""`):
				return values, fmt.Errorf("%w: the name or the value at byte %d of the body has %d bytes, and only some fields can have more than %d",
					notes.ErrTooLong, start, size, longest)
			case !isNumber && size > 1 && depth == long.Level: // A name, or a value, after which a comma ends what this starts.
				var most int
				most, isLong = long.Most[string(encoded[start+1:position-1])]
				left = timesEscaped*most + len(`""`)
			}
		}
		if values > mostValues {
			return values, fmt.Errorf("%w: the body of this call can have at most %d JSON values and names", notes.ErrTooLong, mostValues)
		}
		if depth > mostNested && !isLong {
			return values, fmt.Errorf("%w: the body has more than %d lists and objects in each other", notes.ErrTooLong, mostNested)
		}
	}
	return values, nil
}

// endOfToken returns where the text, the number or the word that starts here ends.
func endOfToken(encoded []byte, start int) int {
	if encoded[start] == '"' {
		for position := start + 1; position < len(encoded); position++ {
			switch encoded[position] {
			case '\\':
				position++ // The next one is escaped, so it does not end the text.
			case '"':
				return position + 1
			}
		}
		return len(encoded)
	}
	for position := start + 1; position < len(encoded); position++ {
		switch encoded[position] {
		case ' ', '\t', '\r', '\n', '{', '}', '[', ']', ',', ':', '"':
			return position
		}
	}
	return len(encoded)
}
