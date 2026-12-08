package eval

import (
	"context"
	"fmt"
	mathrand "math/rand"
	"strings"
	"time"
)

// Retiring a family from a frozen suite.
//
// Regenerating a frozen suite outright is not a small change: the demo's data
// is anchored to the calendar, and a same-day regeneration was measured to swap
// a third of the questions with nothing else different. So when a family has to
// leave, every other task stays exactly as it was frozen, and only the slots
// the family held are refilled. They go where the sampler's own backfill would
// send them, round-robin over the backfill categories, each taking the first
// task of a fresh draw that the suite does not already ask.
//
// When a task itself was wrong rather than its family, it is replaced in
// place: the frozen task gives way to the current generator's task with the
// same slug, at the same position, and nothing else moves.

// RefreezeOptions says what leaves a frozen suite and what the result is called.
type RefreezeOptions struct {
	Seed int64
	Name string
	// Retire names the categories whose tasks leave the suite.
	Retire []Category
	// RetireSlugs names slug prefixes whose tasks leave the suite, for a family
	// that shares its category with tasks that stay.
	RetireSlugs []string
	// Replace names slug prefixes whose frozen tasks give way, in place, to the
	// current generator's task with the same slug.
	Replace []string
	// VerifyConcurrency bounds how many oracles are resolved at once.
	VerifyConcurrency int
}

// RefreezeReport lists what a refreeze took out and what it put in.
type RefreezeReport struct {
	Retired  []Task
	Added    []Task
	Replaced []TaskReplacement
	Kept     int
}

// TaskReplacement is one frozen task and the regenerated task that took its place.
type TaskReplacement struct {
	Old Task
	New Task
}

// Refreeze returns the frozen suite without the retired categories, at the
// same intent-tier size, with the replaced tasks regenerated in place, stamped
// with this binary's generator version and the live catalog's fingerprint.
// Kept tasks are carried over untouched and must still verify against the live
// instance: a refreeze that quietly dropped one would shrink the suite it
// claims to preserve.
func (g Generator) Refreeze(ctx context.Context, frozen Suite, opts RefreezeOptions) (*Suite, RefreezeReport, error) {
	var report RefreezeReport
	if g.Source == nil || g.Verifier == nil {
		return nil, report, fmt.Errorf("refreeze needs a catalog source and an oracle verifier")
	}
	if len(opts.Retire) == 0 && len(opts.RetireSlugs) == 0 && len(opts.Replace) == 0 {
		return nil, report, fmt.Errorf("refreeze needs a category or task to retire, or a task to replace")
	}
	retire := make(map[Category]bool, len(opts.Retire))
	for _, category := range opts.Retire {
		retire[category] = true
	}
	var kept []Task
	replaceAt := map[int]Task{}
	freed := 0
	retiredBySlug := 0
	for _, task := range frozen.Tasks {
		bySlug := refreezeReplaces(opts.RetireSlugs, task.Slug)
		if bySlug {
			retiredBySlug++
		}
		if !retire[task.Category] && !bySlug {
			if refreezeReplaces(opts.Replace, task.Slug) {
				replaceAt[len(kept)] = task
			}
			kept = append(kept, task)
			continue
		}
		report.Retired = append(report.Retired, task)
		if task.Tier != TierExecution {
			freed++
		}
	}
	if len(opts.Retire) != 0 && len(report.Retired) == retiredBySlug {
		return nil, report, fmt.Errorf("the frozen suite has no task in the retired categories")
	}
	if len(opts.RetireSlugs) != 0 && retiredBySlug == 0 {
		return nil, report, fmt.Errorf("the frozen suite has no task whose slug starts with %s", strings.Join(opts.RetireSlugs, " or "))
	}
	if len(opts.Replace) != 0 && len(replaceAt) == 0 {
		return nil, report, fmt.Errorf("the frozen suite has no task whose slug starts with %s", strings.Join(opts.Replace, " or "))
	}
	report.Kept = len(kept) - len(replaceAt)
	var unchanged []Task
	for index, task := range kept {
		if _, replaced := replaceAt[index]; !replaced {
			unchanged = append(unchanged, task)
		}
	}

	snapshot, err := g.Source.Snapshot(ctx)
	if err != nil {
		return nil, report, err
	}
	stillValid, err := g.VerifyTasks(ctx, append([]Task(nil), unchanged...), opts.Seed, opts.VerifyConcurrency)
	if err != nil {
		return nil, report, err
	}
	if len(stillValid) != len(unchanged) {
		valid := make(map[string]bool, len(stillValid))
		for _, task := range stillValid {
			valid[task.ID] = true
		}
		var lost []string
		for _, task := range unchanged {
			if !valid[task.ID] {
				lost = append(lost, firstNonEmpty(task.Slug, task.ID))
			}
		}
		return nil, report, fmt.Errorf("%d kept task(s) no longer verify against the live instance: %s",
			len(lost), strings.Join(lost, ", "))
	}

	var candidates []Task
	for _, family := range candidateFamilies {
		candidates = append(candidates, family.Generate(snapshot, opts.Seed)...)
	}
	draw, err := g.VerifyTasks(ctx, candidates, opts.Seed, opts.VerifyConcurrency)
	if err != nil {
		return nil, report, err
	}
	if kept, report.Replaced, err = replaceInPlace(kept, replaceAt, draw); err != nil {
		return nil, report, err
	}
	tasks, added, err := refillRetiredSlots(kept, draw, freed, retire, opts.Seed)
	if err != nil {
		return nil, report, err
	}
	report.Added = added

	suite := frozen
	suite.Name = firstNonEmpty(strings.TrimSpace(opts.Name), frozen.Name)
	suite.CreatedAt = time.Time{}
	suite.CatalogFingerprint = snapshot.Fingerprint
	suite.Generator = GeneratorMeta{Version: GeneratorVersion, Seed: frozen.Generator.Seed, Scale: frozen.Generator.Scale}
	suite.Tasks = tasks
	if err := suite.Normalize(); err != nil {
		return nil, report, err
	}
	return &suite, report, nil
}

// refillRetiredSlots returns the kept tasks with the freed slots refilled from
// a verified draw, and the tasks it added.
func refillRetiredSlots(kept, draw []Task, freed int, retire map[Category]bool, seed int64) ([]Task, []Task, error) {
	intent, _ := partitionExecutionTwins(draw)
	_, generated := partitionCuratedTasks(intent)

	// The draw is ordered exactly as the sampler orders it, with one generator
	// stepping through the categories in quota order, so "the first task the
	// suite does not already ask" means the same thing here as in a generation.
	rng := mathrand.New(mathrand.NewSource(seed))
	byCategory := make(map[Category][]Task, len(categoryQuotaSpecs))
	for _, spec := range categoryQuotaSpecs {
		var items []Task
		for _, task := range generated {
			if task.Category == spec.Category && !retire[task.Category] {
				items = append(items, task)
			}
		}
		byCategory[spec.Category] = orderedCategoryTasks(items, rng)
	}
	asked := make(map[string]bool, 2*len(kept))
	for _, task := range kept {
		asked[taskStructureKey(task)] = true
		asked[refreezePromptKey(task)] = true
	}
	var added []Task
	for len(added) < freed {
		progress := false
		for _, spec := range categoryQuotaSpecs {
			if !spec.Backfill || len(added) == freed {
				continue
			}
			items := byCategory[spec.Category]
			for len(items) != 0 && (asked[taskStructureKey(items[0])] || asked[refreezePromptKey(items[0])]) {
				items = items[1:]
			}
			if len(items) == 0 {
				byCategory[spec.Category] = nil
				continue
			}
			pick := items[0]
			byCategory[spec.Category] = items[1:]
			asked[taskStructureKey(pick)] = true
			asked[refreezePromptKey(pick)] = true
			added = append(added, pick)
			progress = true
		}
		if !progress {
			return nil, added, fmt.Errorf("the live catalog offers only %d new task(s) for the %d freed slot(s)",
				len(added), freed)
		}
	}

	// Each new task follows the last intent-tier task of its own category, so
	// execution twins stay grouped at the end and the kept tasks keep their
	// relative order.
	tasks := append([]Task(nil), kept...)
	for _, task := range added {
		at := len(tasks)
		for index := len(tasks) - 1; index >= 0; index-- {
			if tasks[index].Tier == TierExecution {
				at = index
				continue
			}
			if tasks[index].Category == task.Category {
				at = index + 1
				break
			}
		}
		tasks = append(tasks[:at], append([]Task{task}, tasks[at:]...)...)
	}
	return tasks, added, nil
}

// replaceInPlace swaps each marked frozen task for the verified draw's task
// with the same slug, keeping its position.
func replaceInPlace(kept []Task, replaceAt map[int]Task, draw []Task) ([]Task, []TaskReplacement, error) {
	if len(replaceAt) == 0 {
		return kept, nil, nil
	}
	bySlug := make(map[string]Task, len(draw))
	for _, task := range draw {
		if _, seen := bySlug[task.Slug]; !seen {
			bySlug[task.Slug] = task
		}
	}
	out := append([]Task(nil), kept...)
	var replaced []TaskReplacement
	var missing []string
	for index := range out {
		old, ok := replaceAt[index]
		if !ok {
			continue
		}
		fresh, found := bySlug[old.Slug]
		if !found {
			missing = append(missing, old.Slug)
			continue
		}
		out[index] = fresh
		replaced = append(replaced, TaskReplacement{Old: old, New: fresh})
	}
	if len(missing) != 0 {
		return nil, nil, fmt.Errorf("the live catalog no longer generates %s", strings.Join(missing, ", "))
	}
	return out, replaced, nil
}

func refreezeReplaces(prefixes []string, slug string) bool {
	for _, prefix := range prefixes {
		if prefix = strings.TrimSpace(prefix); prefix != "" && strings.HasPrefix(slug, prefix) {
			return true
		}
	}
	return false
}

// refreezePromptKey catches a question the suite already asks in the same
// words. The structural key alone would let one through when the generator has
// since changed how it checks that question.
func refreezePromptKey(task Task) string {
	return "prompt\x00" + string(task.Category) + "\x00" + strings.ToLower(strings.TrimSpace(task.Prompt))
}
