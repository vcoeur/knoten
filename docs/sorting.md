# Kinds, types and properties

When you have many notes, it helps to know what each one is: a book that you read, what this book says, or what you think about it. knoten has a few kinds for that. You need none of them to begin: put a note in the inbox, and sort it later or never.

- [The four kinds, and the inbox](#the-four-kinds-and-the-inbox)
- [An example, from a source to an idea](#an-example-from-a-source-to-an-idea)
- [A new note in the browser](#a-new-note-in-the-browser)
- [The note of the day](#the-note-of-the-day)
- [Finding notes by what they are](#finding-notes-by-what-they-are)
- [Your own types: the schema](#your-own-types-the-schema)
- [To repair](#to-repair)

## The four kinds, and the inbox

| Kind | What it holds | Types at the start |
|---|---|---|
| **source** | Something that exists outside of your notes | `article`, `book`, `document`, `media`, `web` |
| **literature** | What one source says, in your words. It always has a link to its source | None, and it needs none |
| **note** | What you think or write yourself | `draft`, `idea`, `journal` |
| **entity** | A person, an organization, a topic or a thing that other notes are about | `organization`, `person`, `thing`, `topic` |
| **inbox** | Whatever is not sorted yet. No rule applies here | None |

The kinds are fixed. The **types** are yours: you can add, change, rename and remove them. A type is also a small list of what such a note should have. These are its **properties**, such as the authors of a book or the address of a page. Some are required, the others are only suggested.

**Why keep apart what a source says and what you think?** In a year, you still know which thought is yours, and where the other one comes from.

## An example, from a source to an idea

You have read a book about gardens. The author first, because the book needs one:

```bash
knoten create "Ann Example" --kind entity --set-property type=person
knoten create "The Garden Book" --kind source --set-property type=book --set-property authors="[[Ann Example]]" --set-property date=2019
```

Then what the book says, one thing in each note:

```bash
knoten create "Oaks grow slowly for ten years" --kind literature --set-property source="[[The Garden Book]]" --body "Ann Example saw this in every garden that she planted."
```

And what you make of it:

```bash
knoten create "Plant first what grows slowest" --kind note --set-property type=idea --body "Flowers can wait a year, an oak cannot: [[Oaks grow slowly for ten years]]."
```

Now each step leads to the next one, also backwards. On the page of the book, "Links to this note" lists what it says, and there you find what you thought about it. The same in the browser needs no commands: see below.

## A new note in the browser

"New note" on the start page, or Alt+C on any page, opens a window. Choose the kind and the type, and it shows the fields that belong to them. Required ones are marked.

- **A link to another note**, such as an author or a source, is chosen from the notes that fit. If the note does not exist yet, you can create it there. If it needs more than a title, as a source does, a second window opens above the first. After that, you are back in the first one, and the link is filled in.
- **If a note with this title exists** and has another kind or type, the window says so, and offers to open it.
- **"Put in the inbox"** keeps the note although something is missing. It needs only a title. To sort it later, open the note and give it a kind and a type.
- **Once you have typed something, a click beside the window does nothing.** "Cancel" and Escape close it.

If something required is missing, the note is not saved, and the window says what.

## The note of the day

"Today" opens a note with the date of today as its title, and makes it if there is none. It has the type that the page of the schema names as "Type of the note of the day", which is `journal` at the start.

- If this type requires more than the date, the window for a new note opens with the date filled in, and you add the rest.
- If you choose no type there, the button "Today" goes away.

## Finding notes by what they are

In "All notes", "Filters" has the kind, the type, a tag and the properties. A link is found by the title of its note, and a date also by its year or month. The same in a terminal:

```bash
knoten list --type book --property authors="Ann Example"
knoten list --kind literature --property source="The Garden Book"
```

The address of the page has the filters too, so you can keep it as a bookmark. For example, `/notes?type=book&property=date=2019` shows the books of 2019. `property` can be there up to 20 times, and `type` once.

## Your own types: the schema

All types and properties together are the schema. "Open the schema" in the settings shows it. Agents can read it, and only you can change it, only in the browser.

- **A type** has a name, a kind, a sentence that says what it is meant for, and the properties that it requires and suggests. Agents choose by this sentence, and so will you.
- **A property** has a form: a text, a number, a date, a web address, a file or a link to a note. It can allow several values. For a link, you can say to which kind and types it leads.
- **Each window changes one type or one property.** Before you save, it shows how many notes the change would leave with something to repair. It never changes a note, except for a new name.
- **A new name** goes into every note that uses it, in the same step. With thousands of notes, that takes some seconds, in which nothing else can be saved.
- **A type that notes have cannot be removed.** Give them another type first.
- **"History"** on that page has all earlier versions, and brings one back. This changes no note. If a type was renamed since, rename it back instead.

`knoten schema` shows the same in a terminal.

### If two devices have changed the schema

Changes of different types and properties are put together. If both changed the same one, sync keeps both versions, and "Conflicts" shows an entry "Two devices have changed the schema." Its page has one choice for each type or property that differs. What only the other version has is taken over unless you choose otherwise. Everything else stays as it is unless you choose the other version.

**If a type was renamed on one device while the other one changed it**, the old name can win, and the notes with the new name are then under "To repair". Rename it in the same way once more: that mends them.

## To repair

A new note must fit the schema. An old one can still stop fitting, for example because you have changed a type, or because sync or an import brought it. Such a note stays as it is, and you can go on changing it. "To repair", in the settings and on the page of the schema, lists these notes and says for each one what is missing or wrong. So does `knoten problems`.

Nothing breaks if you leave them there. A source without its author is still a source.

After an update from knoten 1, nearly all notes are in this list until you have run `knoten convert`: see [From knoten 1 to knoten 2](update-to-2.md).
