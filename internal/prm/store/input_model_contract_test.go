package store

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"reflect"
	"sort"
	"strings"
	"testing"
)

// TestInputModelContract is the structural regression for #168, where the model
// grew `completed_at` and TaskInput did not, so a client sending back the task
// it had just been given lost the completion and still got a 200. That went
// unnoticed for months, and the same shape had come up earlier with
// `participants` on activities.
//
// The decision recorded in #170 is that the tolerant decoder stays: a strict one
// would answer 400 to any client round-tripping a record, on every collection
// here, which is the property #169 just restored for tasks. What was missing was
// not strictness at the edge but a check that the two halves agree, so the
// divergence is caught where it is introduced instead of in somebody's client.
//
// Every JSON field of a model must either be accepted by its input or be listed
// as server-owned, and every field of an input must either exist on the model or
// be listed as write-only. Both lists are checked for rot, so they cannot be
// padded to silence the test: naming a field that does not need to be there is
// itself a failure.
func TestInputModelContract(t *testing.T) {
	// serverOwned: the server sets these and an input must not take them.
	// writeOnly: the input uses these to decide something, the model never
	// returns them under that name.
	pairs := []struct {
		name        string
		model       any
		input       any
		serverOwned []string
		writeOnly   []string
	}{
		{
			name: "Note", model: Note{}, input: NoteInput{},
			serverOwned: []string{"id", "book", "contact", "created_at", "updated_at"},
		},
		{
			name: "ImportantDate", model: ImportantDate{}, input: DateInput{},
			serverOwned: []string{"id", "book", "contact", "created_at", "updated_at"},
		},
		{
			name: "Reminder", model: Reminder{}, input: ReminderInput{},
			// next_at and last_fired_at are the scheduler's own bookkeeping.
			serverOwned: []string{"id", "book", "contact", "next_at", "last_fired_at", "created_at", "updated_at"},
		},
		{
			name: "Activity", model: Activity{}, input: ActivityInput{},
			serverOwned: []string{"id", "book", "contact", "created_at", "updated_at"},
		},
		{
			name: "Task", model: Task{}, input: TaskInput{},
			serverOwned: []string{"id", "book", "contact", "created_at", "updated_at"},
			// `completed` is the flag a client sets; the model answers with the
			// timestamp `completed_at`, which the input also accepts (#169).
			writeOnly: []string{"completed"},
		},
		{
			name: "Gift", model: Gift{}, input: GiftInput{},
			serverOwned: []string{"id", "book", "contact", "created_at", "updated_at"},
		},
		{
			name: "Debt", model: Debt{}, input: DebtInput{},
			// settled_at is stamped when the debt is settled through its own route.
			serverOwned: []string{"id", "book", "contact", "settled_at", "created_at", "updated_at"},
		},
		{
			name: "Pet", model: Pet{}, input: PetInput{},
			serverOwned: []string{"id", "book", "contact", "created_at", "updated_at"},
		},
		{
			name: "LifeEvent", model: LifeEvent{}, input: LifeEventInput{},
			serverOwned: []string{"id", "book", "created_at", "updated_at"},
		},
		{
			name: "LifeEventParticipant", model: LifeEventParticipant{}, input: ParticipantInput{},
		},
		{
			name: "JournalEntry", model: JournalEntry{}, input: JournalInput{},
			serverOwned: []string{"id", "book", "created_at", "updated_at"},
		},
		{
			name: "Relationship", model: Relationship{}, input: RelationshipInput{},
			// group and reverse are derived from the stored direction.
			serverOwned: []string{"id", "book", "contact", "group", "reverse", "created_at", "updated_at"},
			// perspective says which end the client is editing from, so `type`
			// can be read in the right direction. Nothing reads it back.
			writeOnly: []string{"perspective"},
		},
	}

	for _, p := range pairs {
		t.Run(p.name, func(t *testing.T) {
			model := jsonFieldNames(t, p.model)
			input := jsonFieldNames(t, p.input)

			for _, f := range model {
				if containsName(input, f) || containsName(p.serverOwned, f) {
					continue
				}
				t.Errorf("%s returns %q but %T does not accept it and it is not listed as server-owned: "+
					"a client sending back the record it was given would lose that field silently, which is #168. "+
					"Either add the field to the input or, if the server owns it, add it to serverOwned.",
					p.name, f, p.input)
			}

			for _, f := range input {
				if containsName(model, f) || containsName(p.writeOnly, f) {
					continue
				}
				t.Errorf("%T accepts %q but %s never returns it and it is not listed as write-only: "+
					"a client cannot discover that field from any answer. Either return it or add it to writeOnly.",
					p.input, f, p.name)
			}

			// Both lists are checked for rot. Otherwise the cheap way out of a
			// real divergence would be to pad the list until the test is quiet.
			for _, f := range p.serverOwned {
				if !containsName(model, f) {
					t.Errorf("serverOwned lists %q, which %s does not return at all", f, p.name)
				}
				if containsName(input, f) {
					t.Errorf("serverOwned lists %q, but %T does accept it: the list is out of date",
						f, p.input)
				}
			}
			for _, f := range p.writeOnly {
				if !containsName(input, f) {
					t.Errorf("writeOnly lists %q, which %T does not accept at all", f, p.input)
				}
				if containsName(model, f) {
					t.Errorf("writeOnly lists %q, but %s does return it: the list is out of date", f, p.name)
				}
			}
		})
	}
}

// TestInputModelContractCoversEveryInput fails when an *Input type is added to
// the package without a row in the table above, so a new collection cannot slip
// in unchecked.
func TestInputModelContractCoversEveryInput(t *testing.T) {
	// Kept in step with the table by hand on purpose: Go cannot enumerate the
	// types of a package at run time, so the alternative is parsing the source,
	// which buys little over a list that fails loudly when it falls behind.
	covered := []string{
		"ActivityInput", "DateInput", "DebtInput", "GiftInput", "JournalInput",
		"LifeEventInput", "NoteInput", "ParticipantInput", "PetInput",
		"RelationshipInput", "ReminderInput", "TaskInput",
	}
	declared := declaredInputTypes(t)

	sort.Strings(covered)
	sort.Strings(declared)
	if strings.Join(covered, ",") != strings.Join(declared, ",") {
		t.Errorf("the contract table and the package have drifted.\n  table:   %v\n  package: %v\n"+
			"Add the new input to TestInputModelContract with the model it round-trips against.",
			covered, declared)
	}
}

// declaredInputTypes reads the package source for every exported *Input struct,
// which is the only way to notice a collection that was added without a row in
// the table: reflection can walk a type it is handed but cannot list a package.
func declaredInputTypes(t *testing.T) []string {
	t.Helper()
	// The files are walked one by one rather than with parser.ParseDir, which
	// staticcheck flags as deprecated since Go 1.25 (SA1019).
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("reading the package directory: %v", err)
	}
	fset := token.NewFileSet()
	var out []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatalf("parsing %s: %v", name, err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			ts, ok := n.(*ast.TypeSpec)
			if !ok || !ts.Name.IsExported() || !strings.HasSuffix(ts.Name.Name, "Input") {
				return true
			}
			if _, ok := ts.Type.(*ast.StructType); ok {
				out = append(out, ts.Name.Name)
			}
			return true
		})
	}
	if len(out) == 0 {
		t.Fatal("found no *Input types at all, so this check is not checking anything")
	}
	return out
}

func jsonFieldNames(t *testing.T, v any) []string {
	t.Helper()
	rt := reflect.TypeOf(v)
	if rt.Kind() != reflect.Struct {
		t.Fatalf("%T is not a struct", v)
	}
	var out []string
	for i := 0; i < rt.NumField(); i++ {
		f := rt.Field(i)
		if !f.IsExported() {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if name == "" {
			t.Fatalf("%T.%s has no json tag, so its wire name is the Go name: tag it", v, f.Name)
		}
		out = append(out, name)
	}
	return out
}

func containsName(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}
