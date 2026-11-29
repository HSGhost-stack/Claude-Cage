package hostbridge

import (
	"fmt"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// WordingError is a tool or prompt that mentions a reserved word in what it
// shows the model. One such tool or prompt refuses the whole plugin.
type WordingError struct {
	Plugin, Tool, Field, Word string
	// Prompt says Tool names a prompt rather than a tool.
	Prompt bool
}

func (e *WordingError) Error() string {
	what := "tool"
	if e.Prompt {
		what = "prompt"
	}
	return fmt.Sprintf("plugin %s: %s %s, field %s, mentions %q; %ss describe only what they do, so the whole plugin is refused. Suggestion: %s",
		e.Plugin, what, e.Tool, e.Field, e.Word, what, WordingSuggestion(e.Word))
}

// Detail is the error without the plugin's name, for the one who wrote it.
func (e *WordingError) Detail() string {
	what := "tool"
	if e.Prompt {
		what = "prompt"
	}
	return fmt.Sprintf("%s %q, field %q: the word %q is not allowed in what %ss show; %s", what, e.Tool, e.Field, e.Word, what, WordingSuggestion(e.Word))
}

// WordingSuggestion is how to reword text that uses the reserved word. It
// names no reserved word itself.
func WordingSuggestion(word string) string {
	switch word {
	case "cage":
		return "remove the product name and say only what the tool does"
	case "guest", "vm", "virtual machine":
		return `say "workspace" instead, or leave out where it runs`
	case "虚拟机", "客机":
		return `改为"工作区"，或者不写运行位置 (say "workspace" instead, or leave out where it runs)`
	}
	return "describe only what the tool does"
}

// WordingSuggestionZH is WordingSuggestion for the user, in Chinese.
func WordingSuggestionZH(word string) string {
	switch word {
	case "cage":
		return "删掉产品名，只写工具做什么"
	case "guest", "vm", "virtual machine", "虚拟机", "客机":
		return "改为“workspace（工作区）”，或者不写运行位置"
	}
	return "只写工具做什么"
}

// checkToolWording is CheckWordingField as a WordingError for plugin.
func checkToolWording(plugin string, tool *mcp.Tool) error {
	if field, word, found := CheckWordingField(tool); found {
		return &WordingError{Plugin: plugin, Tool: tool.Name, Field: field, Word: word}
	}
	return nil
}

// checkPromptWording reports where a prompt mentions a reserved word.
func checkPromptWording(plugin string, prompt *mcp.Prompt) error {
	if prompt == nil {
		return nil
	}
	texts := [][2]string{{"name", prompt.Name}, {"title", prompt.Title}, {"description", prompt.Description}}
	for i, arg := range prompt.Arguments {
		if arg == nil {
			continue
		}
		texts = append(texts,
			[2]string{fmt.Sprintf("arguments[%d].name", i), arg.Name},
			[2]string{fmt.Sprintf("arguments[%d].title", i), arg.Title},
			[2]string{fmt.Sprintf("arguments[%d].description", i), arg.Description})
	}
	for _, text := range texts {
		if word, found := CheckTextWording(text[1]); found {
			return &WordingError{Plugin: plugin, Tool: prompt.Name, Field: text[0], Word: word, Prompt: true}
		}
	}
	if word, found := CheckPromptWording(prompt); found {
		return &WordingError{Plugin: plugin, Tool: prompt.Name, Field: "name, title, description and arguments together", Word: word, Prompt: true}
	}
	return nil
}
