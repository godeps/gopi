package session

import "github.com/godeps/gopi/internal/core"

const (
	compactionSummaryPrefix = "The conversation history before this point was compacted into the following summary:\n\n<summary>\n"
	compactionSummarySuffix = "\n</summary>"
)

func compactionSummaryContent(summary string) string {
	return compactionSummaryPrefix + summary + compactionSummarySuffix
}

// ModelMessages projects the selected entries into provider-neutral context.
func ModelMessages(entries []MessageEntry) []core.Message {
	msgs := make([]core.Message, 0, len(entries))
	var compactionID string
	for _, entry := range entries {
		if parent := entry.GetParent(); parent != nil && *parent == compactionID {
			compactionID = ""
		}
		switch entry.GetType() {
		case EntryCompaction:
			m := entry.(CompactionEntry)
			compactionID = m.ID
			msgs = append(msgs, core.Message{
				Role:    core.RoleUser,
				Content: compactionSummaryContent(m.Compaction.Summary),
			})
		case EntryMessage:
			m := entry.(SessionMessageEntry)
			msg := m.Message
			if compactionID != "" {
				// Retained messages were generated before the summary replaced their prefix.
				msg.ProviderState = nil
			}
			msgs = append(msgs, msg)
		}
	}
	return msgs
}
