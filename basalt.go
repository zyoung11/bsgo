//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// modelRow is one entry of basalt's /v1/models. Status.Value is loaded, loading, unloaded or
// failed, the same vocabulary llama-server reports, so a client written for llama-server reads
// it unchanged.
type modelRow struct {
	ID     string `json:"id"`
	Status struct {
		Value string `json:"value"`
	} `json:"status"`
}

type modelList struct {
	Data []modelRow `json:"data"`
}

func basaltClient() *http.Client {
	return &http.Client{Timeout: 10 * time.Second}
}

func basaltURL(path string) string {
	return serverOrigin() + path
}

// listModels reads the configured models and their load state.
func listModels() ([]modelRow, error) {
	resp, err := basaltClient().Get(basaltURL("/v1/models"))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var list modelList
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, fmt.Errorf("decode /v1/models: %w", err)
	}
	return list.Data, nil
}

// loadModel asks the server to load one model. A model already loading is waited for, not refused.
func loadModel(name string) error {
	return modelControl("/models/load", name)
}

// unloadModel asks the server to unload one model, which frees the VRAM until the next request.
func unloadModel(name string) error {
	return modelControl("/models/unload", name)
}

func modelControl(path, name string) error {
	body, err := json.Marshal(map[string]string{"model": name})
	if err != nil {
		return fmt.Errorf("encode: %w", err)
	}

	resp, err := basaltClient().Post(basaltURL(path), "application/json", bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusConflict {
		return fmt.Errorf("the server is busy")
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("%s answered %d", path, resp.StatusCode)
	}
	return nil
}
