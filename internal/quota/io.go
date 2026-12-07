package quota

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
)

func writePrivateJSON(path string, value any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	if stat, err := os.Lstat(dir); err != nil || !stat.IsDir() {
		return errors.New("store_unavailable")
	}
	if stat, err := os.Lstat(path); err == nil && !stat.Mode().IsRegular() || err != nil && !os.IsNotExist(err) {
		return errors.New("store_unavailable")
	}
	encoded, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".quota-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.Write(append(encoded, '\n'))
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func doJSONRequest(client *http.Client, request *http.Request, connectError string) (any, string, *int) {
	if client == nil {
		return nil, connectError, nil
	}
	ctx := request.Context()
	response, err := client.Do(request)
	if err != nil {
		if isTimeoutError(ctx, err) {
			return nil, "timeout", nil
		}
		return nil, connectError, nil
	}
	defer response.Body.Close()
	if status := response.StatusCode; status < 200 || status >= 300 {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxErrorBodyBytes))
		switch status {
		case 401, 403:
			return nil, "auth_rejected", &status
		case 429:
			return nil, "rate_limited", &status
		default:
			return nil, "upstream_error", &status
		}
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		if isTimeoutError(ctx, err) {
			return nil, "timeout", nil
		}
		return nil, "network_error", nil
	}
	if len(raw) > maxResponseBytes {
		return nil, "response_too_large", nil
	}
	var document any
	if json.Unmarshal(raw, &document) != nil {
		return nil, "invalid_response", nil
	}
	return document, "", nil
}
