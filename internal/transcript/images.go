// Package transcript recognizes inline image blocks in local CLI histories.
package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

var errInvalid = errors.New("invalid JSON record")

type object = map[string]any

func obj(v any) object { m, _ := v.(object); return m }
func str(v any) string { s, _ := v.(string); return s }

func embedded(v any) bool {
	s := str(v)
	header, body, ok := strings.Cut(s, ",")
	return ok && strings.HasPrefix(header, "data:image/") && strings.HasSuffix(header, ";base64") && body != ""
}

// Only visit known content fields. Tool arguments, arbitrary JSON, text and
// code samples can contain data URIs that are part of the conversation.
func blocks(v any, claude bool) int {
	items, _ := v.([]any)
	n := 0
	for i, item := range items {
		m := obj(item)
		typ := str(m["type"])
		replacement := ""
		if claude {
			if typ == "tool_result" {
				n += blocks(m["content"], true)
			}
			src := obj(m["source"])
			if typ == "image" && src["type"] == "base64" && strings.HasPrefix(str(src["media_type"]), "image/") && str(src["data"]) != "" {
				replacement = "text"
			}
		} else if embedded(m["image_url"]) {
			switch typ {
			case "input_image":
				replacement = "input_text"
			case "image":
				replacement = "text"
			}
		}
		if replacement != "" {
			items[i] = object{"type": replacement, "text": "[image removed]"}
			n++
		}
	}
	return n
}

func codexItem(m object) int {
	switch str(m["type"]) {
	case "message", "UserMessage":
		return blocks(m["content"], false)
	case "function_call_output", "custom_tool_call_output":
		return blocks(m["output"], false)
	}
	return 0
}

func strip(m object, agent string) int {
	if agent == "claude" {
		n := blocks(obj(m["message"])["content"], true) + blocks(m["toolUseResult"], true)
		result := obj(m["toolUseResult"])
		file := obj(result["file"])
		if result["type"] == "image" && str(file["base64"]) != "" {
			file["base64"] = ""
			n++
		}
		return n
	}
	p := obj(m["payload"])
	switch str(m["type"]) {
	case "response_item":
		return codexItem(p)
	case "compacted":
		items, _ := p["replacement_history"].([]any)
		n := 0
		for _, item := range items {
			n += codexItem(obj(item))
		}
		return n
	case "event_msg":
		switch str(p["type"]) {
		case "item_completed", "item_started":
			return codexItem(obj(p["item"]))
		case "user_message":
			images, ok := p["images"].([]any)
			if ok {
				keep := images[:0]
				for _, im := range images {
					if !embedded(im) {
						keep = append(keep, im)
					}
				}
				p["images"] = keep
				return len(images) - len(keep)
			}
		}
	}
	return 0
}

// Stream one record at a time. Unchanged lines are copied byte for byte.
func transform(in io.Reader, out io.Writer, agent string) (int, error) {
	reader := bufio.NewReaderSize(in, 128<<10)
	count := 0
	for lineNo := 1; ; lineNo++ {
		line, err := reader.ReadBytes('\n')
		if err != nil && err != io.EOF {
			return 0, err
		}
		if len(line) == 0 {
			return count, nil
		}
		if !utf8.Valid(line) || !json.Valid(line) || bytes.TrimSpace(line)[0] != '{' {
			return 0, fmt.Errorf("%w on line %d", errInvalid, lineNo)
		}
		if bytes.Contains(line, []byte("base64")) {
			d := json.NewDecoder(bytes.NewReader(line))
			d.UseNumber()
			var record object
			if err := d.Decode(&record); err != nil {
				return 0, err
			}
			if n := strip(record, agent); n > 0 {
				count += n
				line, err = json.Marshal(record)
				if err != nil {
					return 0, err
				}
				line = append(line, '\n')
			}
		}
		if _, err := out.Write(line); err != nil {
			return 0, err
		}
	}
}
