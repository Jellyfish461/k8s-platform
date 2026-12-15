package knowledge

import (
	"strings"
	"unicode/utf8"

	"k8s-platform/internal/store"
)

const maxChunkRunes = 2000

type knowledgeSection struct {
	heading string
	lines   []string
}

// ChunkKnowledgeForType splits SOP steps individually and keeps case
// retrospective sections intact. Oversized chunks are split at paragraph
// boundaries.
func ChunkKnowledgeForType(entryType, title, body string) []store.KnowledgeChunkInput {
	return chunkKnowledge(entryType, title, body)
}

func chunkKnowledge(entryType, title, body string) []store.KnowledgeChunkInput {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	sections := make([]knowledgeSection, 0, 8)
	current := knowledgeSection{heading: "概述"}
	for _, line := range strings.Split(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "## ") {
			sections = appendSection(sections, current)
			current = knowledgeSection{heading: strings.TrimSpace(strings.TrimPrefix(trimmed, "## "))}
			continue
		}
		current.lines = append(current.lines, line)
	}
	sections = appendSection(sections, current)
	if entryType == "sop" {
		sections = expandSOPSections(sections)
	}

	result := make([]store.KnowledgeChunkInput, 0, len(sections))
	for _, item := range sections {
		content := strings.TrimSpace(strings.Join(item.lines, "\n"))
		content = strings.TrimPrefix(content, "# "+title)
		content = strings.TrimSpace(content)
		if content == "" {
			continue
		}
		for _, part := range splitChunkContent(content) {
			result = append(result, store.KnowledgeChunkInput{
				Ordinal: len(result),
				Heading: item.heading,
				Content: part,
			})
		}
	}
	if len(result) == 0 {
		content := strings.TrimSpace(body)
		if content == "" {
			content = title
		}
		result = append(result, store.KnowledgeChunkInput{Content: content})
	}
	return result
}

func expandSOPSections(sections []knowledgeSection) []knowledgeSection {
	result := make([]knowledgeSection, 0, len(sections))
	for _, section := range sections {
		subsections, hasSubheadings := splitSubheadings(section)
		if hasSubheadings {
			result = append(result, subsections...)
			continue
		}
		if strings.Contains(section.heading, "步骤") {
			result = append(result, splitOrderedSteps(section)...)
			continue
		}
		result = append(result, section)
	}
	return result
}

func splitSubheadings(section knowledgeSection) ([]knowledgeSection, bool) {
	result := make([]knowledgeSection, 0, 4)
	current := knowledgeSection{heading: section.heading}
	found := false
	for _, line := range section.lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "### ") {
			found = true
			result = appendSection(result, current)
			current = knowledgeSection{
				heading: section.heading + " · " + strings.TrimSpace(strings.TrimPrefix(trimmed, "### ")),
			}
			continue
		}
		current.lines = append(current.lines, line)
	}
	result = appendSection(result, current)
	if !found {
		return []knowledgeSection{section}, false
	}
	return result, true
}

func splitOrderedSteps(section knowledgeSection) []knowledgeSection {
	result := make([]knowledgeSection, 0, 6)
	current := knowledgeSection{heading: section.heading}
	for _, line := range section.lines {
		step, ok := orderedStepText(line)
		if !ok {
			current.lines = append(current.lines, line)
			continue
		}
		result = appendSection(result, current)
		current = knowledgeSection{
			heading: section.heading + " · " + step,
			lines:   []string{line},
		}
	}
	result = appendSection(result, current)
	if len(result) == 0 {
		return []knowledgeSection{section}
	}
	return result
}

func orderedStepText(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	index := 0
	for index < len(trimmed) && trimmed[index] >= '0' && trimmed[index] <= '9' {
		index++
	}
	if index == 0 || index >= len(trimmed) || (trimmed[index] != '.' && trimmed[index] != ')') {
		return "", false
	}
	text := strings.TrimSpace(trimmed[index+1:])
	if text == "" {
		return "", false
	}
	return text, true
}

func appendSection(sections []knowledgeSection, section knowledgeSection) []knowledgeSection {
	for _, line := range section.lines {
		if strings.TrimSpace(line) != "" {
			return append(sections, section)
		}
	}
	return sections
}

func splitChunkContent(content string) []string {
	if utf8.RuneCountInString(content) <= maxChunkRunes {
		return []string{content}
	}
	paragraphs := strings.Split(content, "\n\n")
	result := make([]string, 0, len(paragraphs))
	var builder strings.Builder
	flush := func() {
		value := strings.TrimSpace(builder.String())
		if value != "" {
			result = append(result, value)
		}
		builder.Reset()
	}
	for _, paragraph := range paragraphs {
		paragraph = strings.TrimSpace(paragraph)
		if paragraph == "" {
			continue
		}
		if builder.Len() > 0 && utf8.RuneCountInString(builder.String())+utf8.RuneCountInString(paragraph)+2 > maxChunkRunes {
			flush()
		}
		if utf8.RuneCountInString(paragraph) > maxChunkRunes {
			runes := []rune(paragraph)
			for len(runes) > 0 {
				take := min(len(runes), maxChunkRunes)
				result = append(result, strings.TrimSpace(string(runes[:take])))
				runes = runes[take:]
			}
			continue
		}
		if builder.Len() > 0 {
			builder.WriteString("\n\n")
		}
		builder.WriteString(paragraph)
	}
	flush()
	if len(result) == 0 {
		return []string{content}
	}
	return result
}
