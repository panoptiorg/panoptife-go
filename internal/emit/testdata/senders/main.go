// Package main sends its requests with functions of its own.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
)

type Order struct {
	ID   string `json:"id"`
	Note string `json:"note"`
}

type Client struct{ base string }

func (c *Client) do(method, path string, in, out any) error {
	data, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequest(method, c.base+path, bytes.NewReader(data))
	if err != nil {
		return err
	}
	return c.send(req, out)
}

func (c *Client) send(req *http.Request, out any) error {
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New(resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func fetch(id string) ([]byte, error) {
	resp, err := http.Get("http://orders:8080/orders/" + id)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}

func add(c *Client, note string) (string, error) {
	var out Order
	err := c.do("POST", "/orders", Order{Note: note}, &out)
	return out.ID, err
}

func change(c *Client, id, note string) error {
	return c.do(http.MethodPut, "/orders/"+id+"?note="+note, nil, nil)
}

func remove(c *Client, id string) error {
	req, err := http.NewRequest(http.MethodDelete, "http://orders:8080/orders/"+id, nil)
	if err != nil {
		return err
	}
	return c.send(req, nil)
}

// all callers get one address, so the call says no more than fetch says
func show(id string) (Order, error) {
	var out Order
	data, err := fetch(id)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(data, &out)
}

// known decodes the answer into a variable of its own, and raw gives the text back.
func known(id string) (string, error) {
	resp, err := http.Get("http://orders:8080/orders/" + id)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	var out Order
	err = json.NewDecoder(resp.Body).Decode(&out)
	return out.Note, err
}

func raw(id string) (string, error) {
	resp, err := http.Get("http://orders:8080/orders/" + id)
	if err != nil {
		return "", err
	}
	var out Order
	data, _ := io.ReadAll(resp.Body)
	err = json.Unmarshal(data, &out)
	return string(data), err
}

func archiveRequest(id string) (*http.Request, error) {
	return http.NewRequest(http.MethodPatch, "http://orders:8080/archive/"+id, nil)
}

func archive(id string) {
	if req, err := archiveRequest(id); err == nil {
		http.DefaultClient.Do(req)
	}
}

func restoreRequest(id string) (*http.Request, error) {
	return http.NewRequest(http.MethodPut, "http://orders:8080/archive/"+id, nil)
}

func restore(c *Client, id string) (Order, error) {
	var out Order
	req, err := restoreRequest(id)
	if err != nil {
		return out, err
	}
	return out, c.send(req, &out)
}

// no function of the program sends this request
func auditRequest(id string) (*http.Request, error) {
	return http.NewRequest(http.MethodPost, "http://orders:8080/audit/"+id, nil)
}

type Settings struct{ OrdersURL string }

func byName(s Settings) { http.Get(s.OrdersURL + "/orders/new") }

// a field that gets two texts has only its own name
type Mirror struct{ address string }

func byMirror(m Mirror) { http.Get(m.address + "/orders/old") }

// together, these functions send more requests than a way to send one
func some(c *Client, path string) {
	c.do("GET", path+"/0", nil, nil)
	c.do("GET", path+"/1", nil, nil)
	c.do("GET", path+"/2", nil, nil)
	c.do("GET", path+"/3", nil, nil)
}

func more(c *Client, path string) {
	some(c, path)
	some(c, path)
}

func load(c *Client) { more(c, "/reports") }

func one(c *Client) { some(c, "/reports") }

func main() {
	load(&Client{})
	one(&Client{})
	byName(Settings{OrdersURL: os.Getenv("SHOP_ORDERS")})
	byMirror(Mirror{address: os.Getenv("FIRST_URL")})
	byMirror(Mirror{address: os.Getenv("SECOND_URL")})
	archive("")
	restore(&Client{}, "")
	auditRequest("")
	c := &Client{base: "http://orders:8080"}
	add(c, "")
	change(c, "", "")
	remove(c, "")
	show("")
	known("")
	raw("")
}
