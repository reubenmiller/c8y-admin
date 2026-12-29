package main

import "testing"

const externalIDsPath = "/identity/globalIds/101/externalIds"

// startIdentity opens the external IDs of a device
func startIdentity(t *testing.T, mode, answer string) (*fakeBackend, *model) {
	t.Helper()
	b, m := startDevices(t, mode)
	b.answers = map[string]string{externalIDsPath: answer}
	press(m, "r enter v left")
	return b, m
}

const oneID = `{"externalIds":[{"externalId":"SN 1,\"a\"","type":"c8y_Serial","managedObject":{"id":"101"}}]}`

func TestExternalIDs(t *testing.T) {
	b, m := startIdentity(t, "dev", oneID)
	wantText(t, m, "External ID", "Type", `SN 1,"a"`, "c8y_Serial", "y copy", "n add", "D remove")
	press(m, "n")
	wantText(t, m, "New external ID of Pump 1", "c8y_Serial")
	press(m, "S 2 enter")
	wantText(t, m, "Add the external ID S2 to Pump 1?", "Type", "External ID")
	press(m, "y D")
	wantText(t, m, "registered as a new one")
	lacksText(t, m, "can't be undone", "Delete Pump 1")
	press(m, "y u")
	wantText(t, m, "Undo:")
	press(m, "y")
	wantRan(t, b, "identity create --device 101 --type=c8y_Serial --name=S2 --force",
		`identity delete --type=c8y_Serial --name=SN 1,"a" --force`,
		`identity create --device 101 --type=c8y_Serial --name=SN 1,"a" --force`)
}

func TestNoExternalIDs(t *testing.T) {
	b, m := startIdentity(t, "dev", `{"externalIds":[]}`)
	wantText(t, m, "No external IDs", "n add")
	press(m, "D")
	lacksText(t, m, "Delete Pump 1")
	wantRan(t, b)
}

func TestReadOnlyExternalIDs(t *testing.T) {
	b, m := startIdentity(t, "prod", oneID)
	lacksText(t, m, "n add", "D remove")
	press(m, "n")
	wantText(t, m, "Read-only session (mode prod)")
	press(m, "y")
	wantText(t, m, `Copied "SN 1`)
	wantRan(t, b)
}

func TestExternalIDsOfAModeWithoutDeleting(t *testing.T) {
	b, m := startIdentity(t, "qual", oneID)
	press(m, "D")
	wantText(t, m, "does not allow deleting")
	press(m, "n x enter y u")
	wantText(t, m, "Nothing to undo")
	wantRan(t, b, "identity create --device 101 --type=c8y_Serial --name=x --force")
}
