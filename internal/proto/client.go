package proto

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type Client struct {
	Server       string
	Token        string
	HTTP         *http.Client
	TransferHTTP *http.Client
}

func NewClient(server, token string, timeout time.Duration) *Client {
	if timeout == 0 {
		timeout = 90 * time.Second
	}
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			Timeout:   30 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 60 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	}
	return &Client{
		Server:       strings.TrimRight(server, "/"),
		Token:        token,
		HTTP:         &http.Client{Timeout: timeout},
		TransferHTTP: &http.Client{Timeout: 0, Transport: transport},
	}
}

func (c *Client) Request(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	return c.RequestWithHeaders(ctx, method, path, body, contentType, nil)
}

func (c *Client) RequestWithHeaders(ctx context.Context, method, path string, body io.Reader, contentType string, headers map[string]string) (*http.Response, error) {
	return c.doRequest(c.HTTP, ctx, method, path, body, contentType, headers)
}

// RequestTransfer executes a streaming request using TransferHTTP without a total body-read timeout.
func (c *Client) RequestTransfer(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	return c.RequestTransferWithHeaders(ctx, method, path, body, contentType, nil)
}

// RequestTransferWithHeaders executes a streaming request with custom headers using TransferHTTP.
func (c *Client) RequestTransferWithHeaders(ctx context.Context, method, path string, body io.Reader, contentType string, headers map[string]string) (*http.Response, error) {
	httpClient := c.TransferHTTP
	if httpClient == nil {
		httpClient = c.HTTP
	}
	return c.doRequest(httpClient, ctx, method, path, body, contentType, headers)
}

func (c *Client) doRequest(httpClient *http.Client, ctx context.Context, method, path string, body io.Reader, contentType string, headers map[string]string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.Server+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.Token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		if v != "" {
			req.Header.Set(k, v)
		}
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		var response ErrorResponse
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&response)
		if response.Error == "" {
			response.Error = resp.Status
		}
		return nil, fmt.Errorf("%s %s: %s", method, path, response.Error)
	}
	return resp, nil
}

func (c *Client) RequestJSON(ctx context.Context, method, path string, body io.Reader, contentType string, target any) error {
	return c.RequestJSONWithHeaders(ctx, method, path, body, contentType, nil, target)
}

func (c *Client) RequestJSONWithHeaders(ctx context.Context, method, path string, body io.Reader, contentType string, headers map[string]string, target any) error {
	resp, err := c.RequestWithHeaders(ctx, method, path, body, contentType, headers)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(target)
}

func (c *Client) GetTask(ctx context.Context, id string) (Task, error) {
	var task Task
	resp, err := c.Request(ctx, http.MethodGet, "/v1/tasks/"+url.PathEscape(id), nil, "")
	if err == nil {
		defer resp.Body.Close()
		err = json.NewDecoder(resp.Body).Decode(&task)
	}
	return task, err
}

func (c *Client) CreateTask(ctx context.Context, request CreateTask) (Task, error) {
	data, err := json.Marshal(request)
	if err != nil {
		return Task{}, err
	}
	resp, err := c.Request(ctx, http.MethodPost, "/v1/tasks", strings.NewReader(string(data)), "application/json")
	if err != nil {
		return Task{}, err
	}
	defer resp.Body.Close()
	var task Task
	err = json.NewDecoder(resp.Body).Decode(&task)
	return task, err
}
