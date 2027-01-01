package main

import (
	"net/http"
	"sync"
	"testing"
)

func TestFirstAdminNamingRace(t *testing.T) {
	const token = "onboarding-race-setup-token"
	t.Setenv("DEEPORG_SETUP_TOKEN", token)
	base, _, _ := bootStoredAgentic(t, "")
	url := base + "/api/v1/setup/admin"
	request := func(email, name string) map[string]any {
		return map[string]any{"token": token, "email": email, "account_name": name, "password": "a long enough password"}
	}

	if status, _, _ := accountsPost(t, url, "", request("ada@example.test", " ")); status != http.StatusBadRequest {
		t.Fatalf("invalid organization name returned %d", status)
	}
	type attempt struct {
		name, cookie string
		status       int
	}
	results := make(chan attempt, 2)
	start := make(chan struct{})
	var group sync.WaitGroup
	for email, name := range map[string]string{"ada@example.test": "Northwind", "ruth@example.test": "Southwind"} {
		group.Go(func() {
			<-start
			status, _, cookie := accountsPost(t, url, "", request(email, name))
			results <- attempt{name, cookie, status}
		})
	}
	close(start)
	group.Wait()
	close(results)
	var winner attempt
	for result := range results {
		switch {
		case result.status == http.StatusOK && winner.cookie == "" && result.cookie != "":
			winner = result
		case result.status == http.StatusConflict && result.cookie == "":
		default:
			t.Fatalf("unexpected setup result: %d", result.status)
		}
	}
	if winner.cookie == "" {
		t.Fatal("no founding login was created")
	}
	var directory struct{ Accounts []struct{ Name, Role string } }
	connectJSON(t, accountsGet(t, base+"/api/v1/accounts", winner.cookie), &directory)
	if len(directory.Accounts) != 1 || directory.Accounts[0].Name != winner.name || directory.Accounts[0].Role != "admin" {
		t.Fatalf("account doesn't match the founding login: %+v", directory)
	}
}
