package ishuman

import "time"

type Label string

const (
	None     Label = ""         // was already there, or arrived in a way we did not see
	Typed    Label = "typed"    // an editor saw it typed, or it appeared at typing speed
	Inserted Label = "inserted" // an editor saw it pasted or completed, or it was too fast to type
	Agent    Label = "agent"    // a coding agent reported writing it
	Moved    Label = "moved"    // existing code cut from one place and put in another
	Unknown  Label = "unknown"  // seen, but the evidence is inconclusive
)

const (
	maxTypingRate  = 15.0 // non-blank characters per second
	tinyEdit       = 20   // below this, speed says nothing: assume a person
	maxHumanSave   = 400  // a bigger single save could be typing or a slow agent
	manyFiles      = 3    // a person rarely changes this many files at one moment
	moveMemory     = 10 * time.Minute
	minMoveLen     = 8 // shorter lines ("}", "else") are too common to track
	evidenceWindow = 5 * time.Second
)

type Line struct {
	Key   string `json:"k"`
	Label Label  `json:"l,omitempty"`
	At    int64  `json:"t,omitempty"` // unix ms when the label was given
	Seen  bool   `json:"s,omitempty"` // an editor saw how it was written
}

func keysOf(lines []Line) []string {
	keys := make([]string, len(lines))
	for i, l := range lines {
		keys[i] = l.Key
	}
	return keys
}

func baseline(keys []string) []Line {
	lines := make([]Line, len(keys))
	for i, k := range keys {
		lines[i].Key = k
	}
	return lines
}

// classify decides how a batch of new characters, spread over some files, was
// produced. sure is false when we have not watched long enough to trust the
// elapsed time.
func classify(chars, files int, elapsed time.Duration, sure bool) Label {
	if chars <= tinyEdit {
		return Typed
	}
	if chars > maxHumanSave && files >= manyFiles {
		return Inserted
	}
	if float64(chars) > maxTypingRate*elapsed.Seconds() {
		if sure {
			return Inserted
		}
		return Unknown
	}
	if chars > maxHumanSave {
		return Unknown
	}
	return Typed
}

type removedLine struct {
	label Label
	at    time.Time
}

// Memory remembers deleted lines, so moves, undo and git stash keep labels.
type Memory map[string]removedLine

func (m Memory) add(key string, label Label, now time.Time) {
	if len(key) < minMoveLen {
		return
	}
	if len(m) > 50000 {
		clear(m)
	}
	m[key] = removedLine{label, now}
}

// Change is one file's part of a batch of simultaneous changes.
type Change struct {
	Path    string
	Old     []Line
	New     []string
	FromGit bool // written by git itself (checkout, pull, stash, ...)
}

type pendingLine struct {
	index int
	old   *Line // the line it replaced, if the pairing is clear
	typed int
}

// apply labels every line of every change and returns the new file states.
func apply(changes []Change, mem Memory, now time.Time, elapsed time.Duration, sure bool) [][]Line {
	matches := make([][]int, len(changes))
	for c, ch := range changes {
		matches[c] = match(keysOf(ch.Old), ch.New)
		kept := make([]bool, len(ch.Old))
		for _, i := range matches[c] {
			if i >= 0 {
				kept[i] = true
			}
		}
		for i, l := range ch.Old {
			if !kept[i] {
				mem.add(l.Key, l.Label, now)
			}
		}
	}

	results := make([][]Line, len(changes))
	pending := make([][]pendingLine, len(changes))
	total := 0
	for c, ch := range changes {
		out := make([]Line, len(ch.New))
		results[c] = out
		prev := -1 // last matched line in Old
		for j := 0; j < len(ch.New); {
			if i := matches[c][j]; i >= 0 {
				out[j] = ch.Old[i]
				prev = i
				j++
				continue
			}
			end := j
			for end < len(ch.New) && matches[c][end] < 0 {
				end++
			}
			oldEnd := len(ch.Old)
			if end < len(ch.New) {
				oldEnd = matches[c][end]
			}
			removed := ch.Old[prev+1 : oldEnd]
			for n := 0; j < end; j, n = j+1, n+1 {
				key := ch.New[j]
				out[j] = Line{Key: key, At: now.UnixMilli()}
				if key == "" {
					continue
				}
				if r, ok := mem[key]; ok && (ch.FromGit || now.Sub(r.at) < moveMemory) {
					out[j].Label = r.label
					if r.label == None && !ch.FromGit {
						out[j].Label = Moved
					}
					continue
				}
				if ch.FromGit {
					continue
				}
				p := pendingLine{index: j, typed: len(key)}
				if len(removed) == end-(j-n) {
					p.old = &removed[n]
					p.typed = typedChars(removed[n].Key, key)
				}
				total += p.typed
				pending[c] = append(pending[c], p)
			}
		}
	}

	files := 0
	for _, p := range pending {
		if len(p) > 0 {
			files++
		}
	}
	label := classify(total, files, elapsed, sure)
	for c := range changes {
		for _, p := range pending[c] {
			l := &results[c][p.index]
			l.Label = label
			// A small tweak does not change who wrote the line.
			if p.old != nil && p.old.Label != None && p.typed*2 < len(l.Key) {
				l.Label, l.At, l.Seen = p.old.Label, p.old.At, p.old.Seen
			}
		}
	}
	return results
}

// relabel applies direct evidence to the lines that appeared since a time. The
// function returns false to leave a line as it is.
func relabel(lines []Line, since time.Time, evidence func(l *Line) bool) (changed bool) {
	for i := range lines {
		l := &lines[i]
		if l.At >= since.UnixMilli() && l.Label != None && l.Label != Moved && evidence(l) {
			changed = true
		}
	}
	return changed
}

// fromEditor uses what an editor saw, unless an agent reported the line.
func fromEditor(seen map[string]Label) func(*Line) bool {
	return func(l *Line) bool {
		to, ok := seen[l.Key]
		if !ok || l.Label == Agent {
			return false
		}
		l.Label, l.Seen = to, true
		return true
	}
}

// fromAgent is for a file the agent says it edited.
func fromAgent(l *Line) bool {
	l.Label = Agent
	return true
}

// fromCommand is for files that changed while an agent's command ran. The
// person may have been typing meanwhile, so what an editor saw stays.
func fromCommand(l *Line) bool {
	if l.Seen {
		return false
	}
	l.Label = Agent
	return true
}
