package store

import "testing"

// A task is read back with completed_at and no completed field, so a client
// that returns the record it was given sends only completed_at. Before this
// was accepted the server read an absent completed as an explicit "not done"
// and wiped the completion, answering 200 all the same.

func TestUpdateTaskKeepsCompletionSentAsCompletedAt(t *testing.T) {
	s := openTestStore(t)
	sc := scopeA()

	open, err := s.CreateTask(sc, TaskInput{Title: "send the book"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	done, err := s.UpdateTask(userA, open.ID, TaskInput{Title: "send the book", Completed: true})
	if err != nil {
		t.Fatalf("UpdateTask complete: %v", err)
	}
	if done.CompletedAt == nil {
		t.Fatal("task should be completed")
	}

	// Exactly what a read gives back: completed_at set, no completed field.
	again, err := s.UpdateTask(userA, open.ID, TaskInput{Title: "send the book", CompletedAt: done.CompletedAt})
	if err != nil {
		t.Fatalf("UpdateTask round-trip: %v", err)
	}
	if again.CompletedAt == nil {
		t.Fatal("sending the record back reopened the task: completion was dropped")
	}
	if *again.CompletedAt != *done.CompletedAt {
		t.Errorf("completion time moved: %d -> %d", *done.CompletedAt, *again.CompletedAt)
	}
}

func TestUpdateTaskCompletedAtIgnoresTheClientClock(t *testing.T) {
	s := openTestStore(t)
	sc := scopeA()

	open, err := s.CreateTask(sc, TaskInput{Title: "call the vet"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	// A client picking its own completion date must not get it.
	clientClock := int64(1)
	done, err := s.UpdateTask(userA, open.ID, TaskInput{Title: "call the vet", CompletedAt: &clientClock})
	if err != nil {
		t.Fatalf("UpdateTask: %v", err)
	}
	if done.CompletedAt == nil {
		t.Fatal("completed_at should complete the task")
	}
	if *done.CompletedAt == clientClock {
		t.Error("the server took the completion time from the client")
	}
}

func TestUpdateTaskStillReopensWhenNeitherNameSaysDone(t *testing.T) {
	s := openTestStore(t)
	sc := scopeA()

	open, err := s.CreateTask(sc, TaskInput{Title: "water the plants"})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := s.UpdateTask(userA, open.ID, TaskInput{Title: "water the plants", Completed: true}); err != nil {
		t.Fatalf("UpdateTask complete: %v", err)
	}
	// completed_at null and completed false is how a task is reopened; the
	// alias must not take that away.
	reopened, err := s.UpdateTask(userA, open.ID, TaskInput{Title: "water the plants"})
	if err != nil {
		t.Fatalf("UpdateTask reopen: %v", err)
	}
	if reopened.CompletedAt != nil {
		t.Error("task should be open again")
	}
}

func TestCreateTaskAcceptsCompletedAt(t *testing.T) {
	s := openTestStore(t)
	sc := scopeA()

	clientClock := int64(1)
	done, err := s.CreateTask(sc, TaskInput{Title: "already done", CompletedAt: &clientClock})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if done.CompletedAt == nil {
		t.Fatal("completed_at should create a completed task")
	}
	if *done.CompletedAt == clientClock {
		t.Error("the server took the completion time from the client")
	}
}
