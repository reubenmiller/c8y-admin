package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// agent simulates the devices of the demo. The answers are texts from this file: nothing is run on
// this computer
type agent struct {
	target string
	names  map[string]string // of the devices which are available. The others never answer
	client http.Client
}

type operation struct {
	ID       string                 `json:"id"`
	DeviceID string                 `json:"deviceId"`
	Command  *struct{ Text string } `json:"c8y_Command"`
	Restart  json.RawMessage        `json:"c8y_Restart"`
}

func (a *agent) request(method, path string, body, answer any) error {
	var in io.Reader
	if body != nil {
		text, err := json.Marshal(body)
		if err != nil {
			return err
		}
		in = bytes.NewReader(text)
	}
	req, err := http.NewRequest(method, a.target+path, in)
	if err != nil {
		return err
	}
	req.SetBasicAuth(os.Getenv("AGENT_USER"), os.Getenv("AGENT_PASSWORD"))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := a.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s: %s", method, path, resp.Status)
	}
	if answer == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(answer)
}

func (a *agent) run() {
	for {
		time.Sleep(300 * time.Millisecond)
		var found struct{ Operations []operation }
		if err := a.request(http.MethodGet, "/devicecontrol/operations?status=PENDING&pageSize=200", nil, &found); err != nil {
			log.Print(err)
			continue
		}
		for _, op := range found.Operations {
			name, ok := a.names[op.DeviceID]
			if !ok {
				name = a.find(op.DeviceID)
			}
			if name == "" {
				continue
			}
			if err := a.update(op, map[string]any{"status": "EXECUTING"}); err != nil {
				log.Print(err)
				continue
			}
			go a.execute(op, name)
		}
	}
}

// find returns the name of an available device
func (a *agent) find(id string) string {
	var device struct {
		Name         string
		Availability struct{ Status string } `json:"c8y_Availability"`
	}
	if err := a.request(http.MethodGet, "/inventory/managedObjects/"+id, nil, &device); err != nil {
		log.Print(err)
		return ""
	}
	if device.Availability.Status != "AVAILABLE" {
		device.Name = ""
	}
	a.names[id] = device.Name
	return device.Name
}

func (a *agent) update(op operation, body map[string]any) error {
	return a.request(http.MethodPut, "/devicecontrol/operations/"+op.ID, body, nil)
}

func (a *agent) execute(op operation, name string) {
	body := map[string]any{"status": "SUCCESSFUL"}
	switch {
	case op.Command != nil:
		time.Sleep(700 * time.Millisecond)
		result, ok := shell(name, op.Command.Text)
		body["c8y_Command"] = map[string]string{"text": op.Command.Text, "result": result}
		if !ok {
			body["status"], body["failureReason"] = "FAILED", "Command returned a non-zero exit code. code=127"
		}
	case op.Restart != nil:
		time.Sleep(4 * time.Second)
	default:
		body["status"], body["failureReason"] = "FAILED", "The simulated device only knows c8y_Command and c8y_Restart"
	}
	if err := a.update(op, body); err != nil {
		log.Print(err)
	}
}

// shell returns the simulated output of a command
func shell(name, command string) (string, bool) {
	words := strings.Fields(command)
	if len(words) == 0 {
		return "", true
	}
	switch words[0] {
	case "echo":
		return strings.Join(words[1:], " ") + "\n", true
	case "hostname":
		return name + "\n", true
	case "uname":
		return "Linux " + name + " 6.6.51 #1 SMP PREEMPT aarch64 GNU/Linux\n", true
	case "uptime":
		return " 10:42:07 up 12 days,  3:18,  1 user,  load average: 0.21, 0.17, 0.11\n", true
	case "date":
		return time.Now().UTC().Format(time.UnixDate) + "\n", true
	case "true":
		return "", true
	case "df":
		return "Filesystem      Size  Used Avail Use% Mounted on\n/dev/mmcblk0p2   15G  4.1G  9.9G  30% /\ntmpfs           484M  1.1M  483M   1% /run\n", true
	case "free":
		return "               total        used        free\nMem:          991420      312044      402188\nSwap:              0           0           0\n", true
	case "ls":
		return "device.conf\nlogs\nplugins\n", true
	case "ps":
		out := "  PID USER     COMMAND\n    1 root     /sbin/init\n"
		for i := range 60 {
			out += fmt.Sprintf("%5d root     /usr/bin/worker --id %d\n", 200+i, i)
		}
		return out, true
	}
	return "sh: 1: " + words[0] + ": not found\n(the demo only simulates echo, hostname, uname, uptime, date, df, free, ls and ps)\n", false
}
