package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/omwk/go-admin-api/internal/kernel/logger"
)

const maxResponseNotes = 100

func decodeResponseNotes(raw json.RawMessage) (map[string]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, invalidWithMessage("响应说明必须是对象")
	}
	notes := make(map[string]string)
	for item := 1; decoder.More(); item++ {
		if item > maxResponseNotes {
			return nil, responseNotesCountError()
		}
		token, err := decoder.Token()
		if err != nil {
			return nil, invalid()
		}
		path := token.(string) // The decoder yields a string for each object key.
		var description *string
		if err := decoder.Decode(&description); err != nil || description == nil {
			return nil, invalidWithMessage(fmt.Sprintf("响应说明的第 %d 项说明必须是字符串", item))
		}
		if err := validateResponseNote(item, path, *description); err != nil {
			return nil, err
		}
		notes[path] = *description
	}
	return notes, nil
}

func responseNotesCountError() error {
	return invalidWithMessage(fmt.Sprintf("响应说明最多 %d 项，第 %d 项超出限制", maxResponseNotes, maxResponseNotes+1))
}

func validateResponseNote(item int, path, description string) error {
	const maxLength = 300
	switch {
	case utf8.RuneCountInString(path) > maxLength:
		return invalidWithMessage(fmt.Sprintf("响应说明的第 %d 项路径不能超过 %d 字符", item, maxLength))
	case utf8.RuneCountInString(description) > maxLength:
		return invalidWithMessage(fmt.Sprintf("响应说明的第 %d 项说明不能超过 %d 字符", item, maxLength))
	default:
		return nil
	}
}

func validateResponseNotes(notes map[string]string) error {
	if len(notes) > maxResponseNotes {
		return responseNotesCountError()
	}
	for i, path := range slices.Sorted(maps.Keys(notes)) {
		if err := validateResponseNote(i+1, path, notes[path]); err != nil {
			return err
		}
	}
	return nil
}

func warnUnresolvedResponseNotes(ctx context.Context, endpoint Endpoint) {
	if len(endpoint.ResponseNotes) == 0 || len(normalizeTemplate(endpoint.ResponseSample)) == 0 {
		return
	}
	decoder := json.NewDecoder(bytes.NewReader(endpoint.ResponseSample))
	decoder.UseNumber()
	var sample any
	if err := decoder.Decode(&sample); err != nil {
		return // HTTP decoding and JSONB storage already validate the JSON sample.
	}
	unmatched := 0
	for path := range endpoint.ResponseNotes {
		if !responseNotePathExists(sample, path) {
			unmatched++
		}
	}
	if unmatched > 0 {
		logger.From(ctx).WarnContext(ctx, "response note paths missing from sample",
			"module", "integration", "action", "validate_response_notes",
			"integration_id", endpoint.IntegrationID, "endpoint_id", endpoint.ID, "unmatched_paths", unmatched)
	}
}

func responseNotePathExists(sample any, path string) bool {
	path = strings.TrimPrefix(path, "$.")
	candidates := []any{sample}
	for _, segment := range strings.Split(path, ".") {
		key, array := strings.CutSuffix(segment, "[]")
		var next []any
		for _, candidate := range candidates {
			if key != "" || !array {
				object, _ := candidate.(map[string]any)
				var found bool
				candidate, found = object[key]
				if !found {
					continue
				}
			}
			if array {
				items, _ := candidate.([]any)
				next = append(next, items...)
			} else {
				next = append(next, candidate)
			}
		}
		if len(next) == 0 {
			return false
		}
		candidates = next
	}
	return true
}
