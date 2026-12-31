package core

import (
	"slices"
	"testing"
)

func TestGoalRepairDiff(t *testing.T) {
	for _, tc := range []struct {
		old, next      []string
		prefix         int
		removed, added []int
	}{
		{[]string{"a", "b", "c"}, []string{"x", "b", "c"}, 1, nil, []int{1}},
		{[]string{"a", "b", "c"}, []string{"b", "x", "c"}, 1, nil, []int{2}},
		{[]string{"a", "b", "c"}, []string{"c", "b"}, 1, []int{2}, []int{2}},
		{[]string{"a", "a", "b"}, []string{"a", "b"}, 0, []int{2}, nil},
		{[]string{"a", "b"}, nil, 2, nil, nil},
		{nil, []string{"a", "b"}, 0, nil, []int{1, 2}},
	} {
		removed, added := goalRouteDiff(tc.old, tc.prefix, tc.next)
		if !slices.Equal(removed, tc.removed) || !slices.Equal(added, tc.added) {
			t.Fatalf("diff %+v got %v %v", tc, removed, added)
		}
	}
}
