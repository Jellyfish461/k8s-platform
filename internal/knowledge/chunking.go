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

// ChunkKnowledge splits SOPs and cases by Markdown second-level headings. SOP
// steps and case retrospective sections therefore stay together, while
// oversized sections are split at paragraph boundaries.
func ChunkKnowledge(title, body string) []store.KnowledgeChunkInput {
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
