package listrows

import (
	"strconv"
	"strings"
	"unicode"

	"github.com/godeps/gopi/internal/components/chrome"
	"github.com/godeps/gopi/internal/components/listpicker"
	"github.com/godeps/gopi/internal/util/gitx"
)

// ChangeConfig returns chrome copy for the changed-files picker.
func ChangeConfig() listpicker.ShowConfig {
	return listpicker.ShowConfig{
		Title: "Changes", FilterHint: "filter changed files…",
		Empty: "No changes", EmptyFilter: "No changed files match %q",
		Hint: chrome.ListHint("review"),
	}
}

// ChangeItems maps git changes into rows, in the order git reported them. A
// rename or copy keeps showing where it came from, so the old path rides on
// the detail column.
func ChangeItems(changes []gitx.Change) []listpicker.Item {
	items := make([]listpicker.Item, 0, len(changes))
	for _, change := range changes {
		detail := statusLabel(change.Status)
		if change.Status == 'U' {
			detail = "Unresolved conflict"
		} else if change.OldPath != "" {
			detail += " from " + displayPath(change.OldPath)
		}
		items = append(items, listpicker.Item{
			ID: change.Path, Primary: displayPath(change.Path),
			Detail: detail, Keywords: change.Path + " " + change.OldPath,
		})
	}
	return items
}

func displayPath(path string) string {
	if strings.ContainsFunc(path, unicode.IsControl) {
		return strconv.Quote(path)
	}
	return path
}

func statusLabel(status byte) string {
	switch status {
	case 'M':
		return "Modified"
	case 'A':
		return "Added"
	case 'D':
		return "Deleted"
	case 'R':
		return "Renamed"
	case 'C':
		return "Copied"
	case 'T':
		return "Type changed"
	case '?':
		return "New file"
	default:
		return "Changed"
	}
}
