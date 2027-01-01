package core

import "testing"

func TestDatabaseCallCounter(t *testing.T) {
	ctx, count := WithDatabaseCallCounter(t.Context())
	if databaseBudgetFrom(ctx) != nil || spendDatabaseCall(ctx) != nil || count() != 1 {
		t.Fatal("a counter must not activate a budget")
	}
	parent, err := WithPhysicalDatabaseCallBudget(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	child, err := WithDatabaseCallBudget(parent, 3)
	if err != nil {
		t.Fatal(err)
	}
	if spendDatabaseCall(child) != nil || spendDatabaseCall(child) != nil ||
		spendDatabaseCall(child) != ErrDatabaseCallBudgetExceeded || count() != 3 {
		t.Fatal("counter changed nested limits or counted a refused dispatch")
	}
}
