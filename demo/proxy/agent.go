package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

// agent simulates the devices of the demo. The answers are texts from this file: nothing is run on
// this computer
type agent struct {
	target string
	names  map[string]string // of the devices which are available. The others never answer
	client http.Client
	// changing: the JSON of a device is read and written as a whole
	changing sync.Mutex
	files    map[string]string // the configurations which were sent to the devices
}

type software struct {
	Name    string `json:"name"`
	Version string `json:"version"`
	Type    string `json:"softwareType,omitempty"`
	URL     string `json:"url,omitempty"`
	Action  string `json:"action,omitempty"`
}

type operation struct {
	ID       string                 `json:"id"`
	DeviceID string                 `json:"deviceId"`
	Command  *struct{ Text string } `json:"c8y_Command"`
	Service  *struct {
		Command string `json:"command"`
	} `json:"c8y_ServiceCommand"` // DeviceID is the one of the service then
	Restart  json.RawMessage `json:"c8y_Restart"`
	Software []software      `json:"c8y_SoftwareUpdate"`
	Firmware *software       `json:"c8y_Firmware"`
	Config   *config         `json:"c8y_DownloadConfigFile"`
	Upload   *config         `json:"c8y_UploadConfigFile"`
	Logfile  *logfile        `json:"c8y_LogfileRequest"`
	Profile  *struct {
		Firmware *software  `json:"firmware"`
		Software []software `json:"software"`
	} `json:"c8y_DeviceProfile"`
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
		if err := a.bulk(); err != nil {
			log.Print(err)
		}
		var found struct{ Operations []operation }
		if err := a.request(http.MethodGet, "/devicecontrol/operations?status=PENDING&pageSize=200", nil, &found); err != nil {
			log.Print(err)
			continue
		}
		for _, op := range found.Operations {
			name, ok := a.names[op.DeviceID]
			if op.Service != nil {
				name, ok = "service", true
			}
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
	case op.Service != nil:
		time.Sleep(time.Second)
		status := map[string]string{"START": "up", "STOP": "down", "RESTART": "up"}[op.Service.Command]
		if status != "" {
			if err := a.request(http.MethodPut, "/inventory/managedObjects/"+op.DeviceID, map[string]string{"status": status}, nil); err != nil {
				body["status"], body["failureReason"] = "FAILED", err.Error()
			}
		}
	case op.Restart != nil:
		time.Sleep(4 * time.Second)
	case op.Config != nil, op.Upload != nil:
		time.Sleep(time.Second)
		var err error
		if op.Upload != nil {
			err = a.upload(op, name)
		} else {
			err = a.installConfig(op)
		}
		if err != nil {
			body["status"], body["failureReason"] = "FAILED", err.Error()
		}
	case op.Logfile != nil:
		time.Sleep(time.Second)
		address, err := a.logFile(op, name)
		if err != nil {
			body["status"], body["failureReason"] = "FAILED", err.Error()
			break
		}
		op.Logfile.File = address
		body["c8y_LogfileRequest"] = op.Logfile
	case op.Software != nil, op.Firmware != nil, op.Profile != nil:
		time.Sleep(2 * time.Second)
		if op.Profile != nil {
			op.Software, op.Firmware = op.Profile.Software, op.Profile.Firmware
		}
		if err := a.install(op); err != nil {
			body["status"], body["failureReason"] = "FAILED", err.Error()
		}
	default:
		body["status"], body["failureReason"] = "FAILED", "The simulated device does not know this operation"
	}
	if err := a.update(op, body); err != nil {
		log.Print(err)
	}
}

// install changes the software and the firmware in the JSON of the device
func (a *agent) install(op operation) error {
	a.changing.Lock()
	defer a.changing.Unlock()
	path := "/inventory/managedObjects/" + op.DeviceID
	var device struct {
		Software []software `json:"c8y_SoftwareList"`
	}
	if err := a.request(http.MethodGet, path, nil, &device); err != nil {
		return err
	}
	for _, item := range op.Software {
		found := slices.ContainsFunc(device.Software, func(s software) bool { return s.Name == item.Name })
		if item.Action == "delete" && !found {
			return fmt.Errorf("%s is not installed", item.Name)
		}
		device.Software = slices.DeleteFunc(device.Software, func(s software) bool { return s.Name == item.Name })
		if item.Action != "delete" {
			item.Action = ""
			device.Software = append(device.Software, item)
		}
	}
	body := map[string]any{"c8y_SoftwareList": device.Software}
	if op.Firmware != nil {
		body["c8y_Firmware"] = op.Firmware
	}
	return a.request(http.MethodPut, path, body, nil)
}

// bulk creates the operations of bulk operations, and counts their results
func (a *agent) bulk() error {
	var found struct {
		BulkOperations []struct {
			ID        string                     `json:"id"`
			GroupID   string                     `json:"groupId"`
			Prototype map[string]json.RawMessage `json:"operationPrototype"`
			Status    string                     `json:"generalStatus"`
			Progress  *struct{ All int }         `json:"progress"`
		} `json:"bulkOperations"`
	}
	if err := a.request(http.MethodGet, "/devicecontrol/bulkoperations?pageSize=100", nil, &found); err != nil {
		return err
	}
	for _, bulk := range found.BulkOperations {
		path := "/devicecontrol/bulkoperations/" + bulk.ID
		if bulk.Progress == nil {
			var children struct {
				References []struct {
					ManagedObject struct{ ID, Name string } `json:"managedObject"`
				} `json:"references"`
			}
			if err := a.request(http.MethodGet, "/inventory/managedObjects/"+bulk.GroupID+"/childAssets?pageSize=2000", nil, &children); err != nil {
				return err
			}
			for _, child := range children.References {
				body := map[string]any{"deviceId": child.ManagedObject.ID, "deviceName": child.ManagedObject.Name, "bulkOperationId": bulk.ID}
				for name, value := range bulk.Prototype {
					body[name] = value
				}
				if err := a.request(http.MethodPost, "/devicecontrol/operations", body, nil); err != nil {
					return err
				}
			}
			if err := a.request(http.MethodPut, path, map[string]any{"generalStatus": "EXECUTING", "progress": map[string]int{"all": len(children.References)}}, nil); err != nil {
				return err
			}
			continue
		}
		if bulk.Status != "EXECUTING" {
			continue
		}
		var operations struct{ Operations []struct{ Status string } }
		if err := a.request(http.MethodGet, "/devicecontrol/operations?pageSize=2000&bulkOperationId="+bulk.ID, nil, &operations); err != nil {
			return err
		}
		progress := map[string]int{"all": bulk.Progress.All}
		for _, op := range operations.Operations {
			progress[strings.ToLower(op.Status)]++
		}
		status := "EXECUTING"
		if progress["successful"]+progress["failed"] >= bulk.Progress.All {
			status = "SUCCESSFUL"
			if progress["failed"] > 0 {
				status = "FAILED"
			}
		}
		if err := a.request(http.MethodPut, path, map[string]any{"generalStatus": status, "progress": progress}, nil); err != nil {
			return err
		}
	}
	return nil
}

// countAlarms updates the numbers of active alarms of a device, as a tenant does
func (a *agent) countAlarms(device string) error {
	a.changing.Lock()
	defer a.changing.Unlock()
	var found struct{ Alarms []struct{ Severity string } }
	if err := a.request(http.MethodGet, "/alarm/alarms?pageSize=2000&status=ACTIVE&source="+device, nil, &found); err != nil {
		return err
	}
	count := map[string]int{"critical": 0, "major": 0, "minor": 0, "warning": 0}
	for _, alarm := range found.Alarms {
		count[strings.ToLower(alarm.Severity)]++
	}
	return a.request(http.MethodPut, "/inventory/managedObjects/"+device, map[string]any{"c8y_ActiveAlarmsStatus": count}, nil)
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
