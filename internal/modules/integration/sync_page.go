package integration

import (
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"

	"github.com/omwk/go-admin-api/internal/modules/connector"
)

func renderSyncRequest(target *url.URL, endpoint Endpoint, input connector.FetchRequest) ([]byte, error) {
	name, value, err := syncPagination(endpoint, input.Cursor)
	if err != nil {
		return nil, err
	}
	values := make(map[string]any)
	for _, parameter := range endpoint.Parameters {
		switch {
		case parameter.Name == "page_size":
			values[parameter.Name] = input.PageSize
		case parameter.Name == name && parameter.In == "query":
			values[parameter.Name] = value
		case parameter.Required:
			return nil, syncFailure(connector.ErrInvalidRequest)
		}
	}
	rendered, body, err := renderEndpoint(endpoint, values)
	if err != nil {
		return nil, syncFailure(connector.ErrInvalidRequest)
	}
	relative, err := url.ParseRequestURI(rendered)
	if err != nil {
		return nil, syncFailure(connector.ErrInvalidRequest)
	}
	target.RawPath = strings.TrimRight(target.EscapedPath(), "/") + relative.EscapedPath()
	target.Path, err = url.PathUnescape(target.RawPath)
	if err != nil {
		return nil, syncFailure(connector.ErrInvalidRequest)
	}
	query := target.Query()
	for key, entries := range relative.Query() {
		query[key] = entries
	}
	if name != "" {
		query.Set(name, value)
	}
	target.RawQuery = query.Encode()
	return body, nil
}

func syncPagination(endpoint Endpoint, cursor string) (string, string, error) {
	name := endpoint.OffsetParam
	switch endpoint.PaginationMode {
	case "cursor":
		if name == "" {
			name = "cursor"
		}
		return name, cursor, nil
	case "offset":
		if name == "" {
			name = "page"
		}
		page := 0
		if cursor != "" {
			var err error
			page, err = strconv.Atoi(cursor)
			if err != nil || page < 1 || page == math.MaxInt {
				return "", "", syncFailure(connector.ErrInvalidRequest)
			}
		}
		return name, strconv.Itoa(page + 1), nil
	default:
		return "", "", nil
	}
}

func parseSyncPage(endpoint Endpoint, raw json.RawMessage) (connector.FetchResult, int, error) {
	itemsPath := endpoint.ItemsPath
	if itemsPath == "" {
		itemsPath = "data"
	}
	var items []json.RawMessage
	if json.Unmarshal(syncJSONPath(raw, itemsPath), &items) != nil || items == nil {
		return connector.FetchResult{}, 0, syncFailure(connector.ErrInvalidRequest)
	}
	var skipped int
	result := connector.FetchResult{Items: make([]connector.FetchItem, 0, len(items))}
	for _, item := range items {
		id := syncJSONScalar(syncJSONPath(item, endpoint.ExternalIDPath))
		if id == "" {
			skipped++
			continue
		}
		result.Items = append(result.Items, connector.FetchItem{ExternalID: id, Payload: item})
	}
	if len(items) != 0 && (endpoint.PaginationMode == "cursor" || endpoint.PaginationMode == "offset") {
		result.NextCursor = syncJSONScalar(syncJSONPath(raw, endpoint.CursorPath))
		result.HasMore = result.NextCursor != ""
	}
	return result, skipped, nil
}

func syncJSONPath(raw json.RawMessage, path string) json.RawMessage {
	path = strings.TrimPrefix(path, "$.")
	if path == "" {
		return nil
	}
	for _, key := range strings.Split(path, ".") {
		var object map[string]json.RawMessage
		if json.Unmarshal(raw, &object) != nil {
			return nil
		}
		raw = object[key]
	}
	return raw
}

func syncJSONScalar(raw json.RawMessage) string {
	var value string
	if json.Unmarshal(raw, &value) == nil {
		if strings.TrimSpace(value) == "" {
			return ""
		}
		return value
	}
	var number json.Number
	if json.Unmarshal(raw, &number) == nil {
		return number.String()
	}
	return ""
}
