package main

import (
	"bytes"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"time"
)

// config is what an operation says about a configuration
type config struct {
	Type string `json:"type"`
	Name string `json:"name"`
	URL  string `json:"url"`
}

func (a *agent) configuration(device, name, kind string) string {
	a.changing.Lock()
	defer a.changing.Unlock()
	if text, ok := a.files[device+kind]; ok {
		return text
	}
	if kind == "mosquitto.conf" {
		return "listener 1883 127.0.0.1\nallow_anonymous true\npersistence false\n"
	}
	return fmt.Sprintf("[device]\nid = %q\ntype = \"demo\"\n\n[mqtt]\nport = 1883\nbind.address = \"127.0.0.1\"\n\n[c8y]\nurl = \"example.cumulocity.com\"\n", name)
}

// upload sends the file as an event with an attachment
func (a *agent) upload(op operation, name string) error {
	kind := op.Upload.Type
	var event struct{ ID string }
	err := a.request(http.MethodPost, "/event/events", map[string]any{
		"source": map[string]string{"id": op.DeviceID}, "type": kind, "text": kind + " was uploaded", "time": time.Now().Format(time.RFC3339),
	}, &event)
	if err != nil {
		return err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", path.Base(kind))
	if err != nil {
		return err
	}
	if _, err := io.WriteString(part, a.configuration(op.DeviceID, name, kind)); err != nil {
		return err
	}
	if err := form.Close(); err != nil {
		return err
	}
	_, err = a.transfer(http.MethodPost, "/event/events/"+event.ID+"/binaries", form.FormDataContentType(), &body)
	return err
}

// installConfig keeps the file. Only files of the fake server are read, and nothing else in the network
func (a *agent) installConfig(op operation) error {
	text := "# " + op.Config.Name + "\n[mqtt]\nport = 8883\n"
	address, err := url.Parse(op.Config.URL)
	if err != nil {
		return err
	}
	if address.Hostname() == "127.0.0.1" || address.Host == "" {
		data, err := a.transfer(http.MethodGet, address.Path, "", nil)
		if err != nil {
			return err
		}
		text = string(data)
	}
	a.changing.Lock()
	defer a.changing.Unlock()
	a.files[op.DeviceID+op.Config.Type] = text
	return a.request(http.MethodPut, "/inventory/managedObjects/"+op.DeviceID, map[string]any{"c8y_Configuration_" + op.Config.Type: map[string]string{
		"name": op.Config.Name, "type": op.Config.Type, "url": op.Config.URL, "time": time.Now().Format(time.RFC3339)}}, nil)
}

// transfer sends or reads a file
func (a *agent) transfer(method, where, contentType string, body io.Reader) ([]byte, error) {
	req, err := http.NewRequest(method, a.target+where, body)
	if err != nil {
		return nil, err
	}
	req.SetBasicAuth(os.Getenv("AGENT_USER"), os.Getenv("AGENT_PASSWORD"))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err == nil && resp.StatusCode >= http.StatusBadRequest {
		err = fmt.Errorf("%s %s: %s", method, where, resp.Status)
	}
	return data, err
}
