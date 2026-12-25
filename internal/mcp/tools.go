package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/media"
)

// ToolPrefix starts the name of every MCP tool: mcp__<server>__<tool>.
const ToolPrefix = "mcp__"

const maxToolNameLength = 64 // limit of the OpenAI API

var invalidNameChars = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

func (c *catalog) add(serverName string, tool *sdk.Tool) {
	name := exposedName(serverName, tool.Name)
	c.remote[name] = tool.Name
	c.defs = append(c.defs, api.Tool{
		Type: "function",
		Function: api.FunctionDef{
			Name:        name,
			Description: tool.Description,
			Parameters:  objectSchema(tool.InputSchema),
		},
	})
}

// exposedName builds a function name that the model APIs accept. Names that had
// to be changed get a hash suffix, so that they stay unique.
func exposedName(serverName, toolName string) string {
	raw := ToolPrefix + serverName + "__" + toolName
	name := invalidNameChars.ReplaceAllString(raw, "_")
	if name == raw && len(name) <= maxToolNameLength {
		return name
	}
	sum := sha256.Sum256([]byte(raw))
	suffix := "_" + hex.EncodeToString(sum[:4])
	return name[:min(len(name), maxToolNameLength-len(suffix))] + suffix
}

// objectSchema makes sure the schema has the members strict providers require.
func objectSchema(schema any) any {
	src, _ := schema.(map[string]any)
	out := make(map[string]any, len(src)+2)
	for k, v := range src {
		out[k] = v
	}
	out["type"] = "object"
	if _, ok := out["properties"].(map[string]any); !ok {
		out["properties"] = map[string]any{}
	}
	return out
}

func renderResult(res *sdk.CallToolResult) (string, []api.Image) {
	var parts []string
	var images []api.Image
	for _, c := range res.Content {
		switch c := c.(type) {
		case *sdk.TextContent:
			parts = append(parts, c.Text)
		case *sdk.EmbeddedResource:
			if c.Resource != nil && c.Resource.Text != "" {
				parts = append(parts, c.Resource.Text)
			} else if c.Resource != nil {
				parts = append(parts, fmt.Sprintf("[binary resource %s]", c.Resource.URI))
			}
		case *sdk.ResourceLink:
			parts = append(parts, fmt.Sprintf("[resource %s: %s]", c.Name, c.URI))
		case *sdk.ImageContent:
			img, err := media.FromBytes(fmt.Sprintf("%d", len(images)+1), c.Data)
			if err != nil {
				parts = append(parts, fmt.Sprintf("[%v]", err))
				continue
			}
			images = append(images, img)
			parts = append(parts, fmt.Sprintf("[image %s, shown below]", img.Name))
		case *sdk.AudioContent:
			parts = append(parts, fmt.Sprintf("[audio %s, %d bytes, not shown]", c.MIMEType, len(c.Data)))
		}
	}
	if len(parts) == 0 && res.StructuredContent != nil {
		if b, err := json.Marshal(res.StructuredContent); err == nil {
			parts = append(parts, string(b))
		}
	}
	return strings.Join(parts, "\n"), images
}
