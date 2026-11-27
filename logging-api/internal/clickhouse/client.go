// Package clickhouse is a minimal client for ClickHouse's HTTP interface: no driver dependency, and every
// request is plain HTTP that can be reproduced with curl.
package clickhouse

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	baseURL  string
	database string
	user     string
	password string
	http     *http.Client
}

func New(baseURL, database, user, password string) *Client {
	return &Client{
		baseURL:  strings.TrimRight(baseURL, "/"),
		database: database,
		user:     user,
		password: password,
		http:     &http.Client{Timeout: 60 * time.Second},
	}
}

// Ping checks that the server answers.
func (c *Client) Ping(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/ping", nil)
	if err != nil {
		return err
	}
	return c.do(req, nil)
}

// Exec runs one statement without result.
func (c *Client) Exec(ctx context.Context, query string, settings map[string]string) error {
	return c.post(ctx, c.values(nil, settings), strings.NewReader(query), nil)
}

// Insert runs an INSERT whose data (e.g. JSONEachRow lines) is the request body.
func (c *Client) Insert(ctx context.Context, query string, data []byte, settings map[string]string) error {
	values := c.values(nil, settings)
	values.Set("query", query)
	return c.post(ctx, values, bytes.NewReader(data), nil)
}

// Query runs a SELECT with {name:Type} parameters and decodes the rows into rows (a pointer to a slice of
// structs with json tags matching the column names).
func (c *Client) Query(ctx context.Context, query string, params map[string]string, rows any) error {
	values := c.values(params, map[string]string{"output_format_json_quote_64bit_integers": "0"})
	var result struct {
		Data json.RawMessage `json:"data"`
	}
	if err := c.post(ctx, values, strings.NewReader(query+"\nFORMAT JSON"), &result); err != nil {
		return err
	}
	if err := json.Unmarshal(result.Data, rows); err != nil {
		return fmt.Errorf("decoding rows: %w", err)
	}
	return nil
}

func (c *Client) values(params, settings map[string]string) url.Values {
	values := url.Values{}
	if c.database != "" {
		values.Set("database", c.database)
	}
	for name, value := range params {
		values.Set("param_"+name, value)
	}
	for name, value := range settings {
		values.Set(name, value)
	}
	return values
}

func (c *Client) post(ctx context.Context, values url.Values, body io.Reader, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+"/?"+values.Encode(), body)
	if err != nil {
		return err
	}
	return c.do(req, result)
}

func (c *Client) do(req *http.Request, result any) error {
	req.Header.Set("X-ClickHouse-User", c.user)
	req.Header.Set("X-ClickHouse-Key", c.password)
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		message, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("clickhouse: %s: %s", resp.Status, strings.TrimSpace(string(message)))
	}
	if result == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.NewDecoder(resp.Body).Decode(result)
}
