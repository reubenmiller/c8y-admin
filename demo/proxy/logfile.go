package main

import (
	"bytes"
	"fmt"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

// logfile is a request for a log, and where the device put it
type logfile struct {
	LogFile      string `json:"logFile"`
	DateFrom     string `json:"dateFrom"`
	DateTo       string `json:"dateTo"`
	SearchText   string `json:"searchText"`
	MaximumLines int    `json:"maximumLines"`
	File         string `json:"file,omitempty"`
}

// logText has the newest lines of a simulated log which have the search text
func logText(device, kind, search string, lines int, end time.Time) string {
	messages := []string{"INFO  Connected to the local broker", "INFO  Sent the measurements", "DEBUG Heartbeat",
		"WARN  The answer took longer than expected", "INFO  Received an operation", "ERROR Could not read the sensor", "INFO  The sensor answers again"}
	var found []string
	const all = 400
	for i := range all {
		line := fmt.Sprintf("%s %s %s: %s (%d)", end.Add(time.Duration(i-all)*time.Second).Format("2006-01-02T15:04:05Z07:00"), device, kind, messages[i%len(messages)], i)
		if strings.Contains(line, search) {
			found = append(found, line)
		}
	}
	if lines > 0 && len(found) > lines {
		found = found[len(found)-lines:]
	}
	return strings.Join(found, "\n") + "\n"
}

// logFile sends the log as an event with an attachment, and returns its address
func (a *agent) logFile(op operation, name string) (string, error) {
	request := op.Logfile
	var event struct{ ID string }
	err := a.request(http.MethodPost, "/event/events", map[string]any{"source": map[string]string{"id": op.DeviceID}, "type": "c8y_Logfile",
		"text": "Log file " + request.LogFile, "time": time.Now().Format(time.RFC3339)}, &event)
	if err != nil {
		return "", err
	}
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("file", "log.txt")
	if err != nil {
		return "", err
	}
	if _, err := part.Write([]byte(logText(name, request.LogFile, request.SearchText, request.MaximumLines, time.Now()))); err != nil {
		return "", err
	}
	if err := form.Close(); err != nil {
		return "", err
	}
	path := "/event/events/" + event.ID + "/binaries"
	_, err = a.transfer(http.MethodPost, path, form.FormDataContentType(), &body)
	return a.target + path, err
}
