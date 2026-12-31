// SPDX-License-Identifier: MPL-2.0

package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"testing/synctest"
	"time"
)

func noEmit(string, any) {}

// wantTotal checks a list's total, and that it moves only while it counts.
func wantTotal(t *testing.T, what string, todo *TodoState, want time.Duration, counting bool) {
	t.Helper()
	total := todo.Time()
	if total == nil {
		t.Fatalf("%s: no total, want %s", what, want)
	}
	if got := total.Spent(time.Now()).Round(time.Millisecond); got != want {
		t.Fatalf("%s: total %s, want %s", what, got, want)
	}
	if (total.Since != nil) != counting {
		t.Fatalf("%s: counting %v, want %v", what, total.Since != nil, counting)
	}
}

func todoSet(id, status string) string {
	return `{"add":[],"updates":[{"id":"` + id + `","status":"` + status + `","text":null}],"remove":[],"order":[],"clear":false}`
}

// The total follows the agent's work on the list as a whole, whatever
// happens to its steps.
func TestTodoTotalTime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		todo := &TodoState{}
		end := todo.turn(noEmit)
		time.Sleep(5 * time.Second)
		items := todoCall(t, todo, `{"add":["One","Two","Three"],"updates":[],"remove":[],"order":[],"clear":false}`)
		if todo.Time() != nil {
			t.Fatal("a list with no step started has a total")
		}
		one, two, three := items[0].ID, items[1].ID, items[2].ID

		todoCall(t, todo, todoSet(one, "in_progress"))
		time.Sleep(10 * time.Second)
		todoCall(t, todo, todoSet(two, "in_progress"))
		time.Sleep(10 * time.Second)
		wantTotal(t, "two steps at once count once", todo, 20*time.Second, true)

		end()
		time.Sleep(time.Hour)
		wantTotal(t, "between two turns", todo, 20*time.Second, false)
		end = todo.turn(noEmit)
		time.Sleep(5 * time.Second)
		wantTotal(t, "the next turn goes on", todo, 25*time.Second, true)

		todoCall(t, todo, `{"add":[],"updates":[],"remove":["`+two+`"],"order":[],"clear":false}`)
		wantTotal(t, "a removed step takes nothing back", todo, 25*time.Second, true)

		todoCall(t, todo, todoSet(one, "completed"))
		time.Sleep(time.Minute)
		wantTotal(t, "no step in progress", todo, 25*time.Second, false)
		todoCall(t, todo, todoSet(one, "in_progress"))
		time.Sleep(5 * time.Second)
		wantTotal(t, "a reopened step keeps its first stretch", todo, 30*time.Second, true)

		todoCall(t, todo, todoSet(one, "completed"))
		todoCall(t, todo, todoSet(three, "in_progress"))
		time.Sleep(5 * time.Second)
		if !todo.checkOff() {
			t.Fatal("nothing checked off")
		}
		time.Sleep(time.Minute)
		wantTotal(t, "a finished list is still", todo, 35*time.Second, false)

		items = todoCall(t, todo, `{"add":["Four"],"updates":[{"id":"+1","status":"in_progress","text":null}],"remove":[],"order":[],"clear":false}`)
		time.Sleep(5 * time.Second)
		wantTotal(t, "a step added goes on", todo, 40*time.Second, true)

		todoCall(t, todo, `{"add":["New"],"updates":[{"id":"+1","status":"in_progress","text":null}],"remove":[],"order":[],"clear":true}`)
		time.Sleep(2 * time.Second)
		wantTotal(t, "a new list starts from zero", todo, 2*time.Second, true)
		id := todo.Snapshot()[0].ID
		todoCall(t, todo, `{"add":[],"updates":[],"remove":["`+id+`"],"order":[],"clear":false}`)
		todoCall(t, todo, `{"add":["Other"],"updates":[],"remove":[],"order":[],"clear":false}`)
		if todo.Time() != nil {
			t.Fatal("an emptied list left its total to the next one")
		}
		end()
	})
}

// The turn waiting for the user does not count, and the views are told when
// the clock stops and goes on.
func TestTodoTotalWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		backend, todo := &App{}, &TodoState{}
		todoCall(t, todo, `{"add":["One"],"updates":[{"id":"+1","status":"in_progress","text":null}],"remove":[],"order":[],"clear":false}`)
		ctx := toolContext(context.Background(), Config{Todo: todo})
		var events []string
		emit := func(kind string, value any) {
			events = append(events, kind)
			switch kind {
			case "approval":
				wantTotal(t, "when the approval shows", todo, 10*time.Second, false)
				id := value.(map[string]any)["id"].(string)
				time.AfterFunc(time.Hour, func() { backend.Approve(id, true) })
			case "question":
				id := value.(QuestionRequest).ID
				time.AfterFunc(time.Hour, func() { backend.Answer(id, map[string]string{"q1": "yes"}) })
			}
		}
		end := todo.turn(emit)
		time.Sleep(10 * time.Second)
		if !backend.askApproval(ctx, emit, "Run?", "ls") {
			t.Fatal("not approved")
		}
		wantTotal(t, "after the approval", todo, 10*time.Second, true)
		time.Sleep(10 * time.Second)
		if _, err := backend.askUser(ctx, `{"questions":[{"id":"q1","header":"h","question":"Go?","options":[]}]}`, func() {}, emit); err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Second)
		end()
		wantTotal(t, "after the turn", todo, 30*time.Second, false)
		if got := fmt.Sprint(events); got != "[todo todo approval todo todo question todo todo]" {
			t.Fatalf("events: %s", got)
		}
	})
}

// A real run counts, its wait for a usage limit left out.
func TestTodoTotalRun(t *testing.T) {
	cfg, _ := mockModel(t, func(call int, w http.ResponseWriter) {
		if call == 1 {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			fmt.Fprint(w, `{"error":{"type":"usage_limit_reached","resets_in_seconds":2}}`)
			return
		}
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"Done."}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\ndata: [DONE]\n\n")
	})
	todo := &TodoState{}
	todoCall(t, todo, `{"add":["One"],"updates":[{"id":"+1","status":"in_progress","text":null}],"remove":[],"order":[],"clear":false}`)
	cfg.Todo, cfg.ApprovalMode = todo, "yolo"
	cfg.AutoResume = &AutoResume{Enabled: true, Steps: []ResumeStep{{Action: "wait"}}}
	waited, counted := false, false
	started := time.Now()
	err := (&App{}).Run(context.Background(), cfg, []Message{{Role: "user", Content: "Go"}}, Inbox{Steer: func() []Message { return nil }, Next: func() (Message, bool) { return Message{}, false }}, func(kind string, value any) {
		total := todo.Time()
		switch kind {
		case "activity":
			if value.(Activity).State == "limit" {
				waited = total != nil && total.Since == nil
			}
		case "delta":
			counted = total != nil && total.Since != nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	total := todo.Time()
	if !waited || !counted || total == nil || total.Since != nil {
		t.Fatalf("stopped for the limit %v, counted after it %v, at the end %+v", waited, counted, total)
	}
	if spent, took := total.Spent(time.Now()), time.Since(started); spent < 300*time.Millisecond || spent > took-1500*time.Millisecond {
		t.Fatalf("total %s for a run of %s with a wait of 2 s", spent, took)
	}
}

// The total is saved beside the list, whose own JSON does not change; a
// list saved by an older version has none.
func TestTodoTotalSaved(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		todo := &TodoState{}
		end := todo.turn(noEmit)
		defer end()
		todoCall(t, todo, `{"add":["One"],"updates":[{"id":"+1","status":"in_progress","text":null}],"remove":[],"order":[],"clear":false}`)
		time.Sleep(90 * time.Second)

		wantTotal(t, "a copy is still", todo.Copy(), 90*time.Second, false)
		data, _ := json.Marshal(todo)
		var plain []TodoItem
		if err := json.Unmarshal(data, &plain); err != nil || len(plain) != 1 {
			t.Fatalf("the list is no plain array any more: %v, %s", err, data)
		}
		saved := todo.Seconds()
		time.Sleep(time.Hour) // 1loop is closed

		read := &TodoState{}
		if err := json.Unmarshal(data, read); err != nil {
			t.Fatal(err)
		}
		if read.Time() != nil || read.Copy().Time() != nil {
			t.Fatal("a list without a saved total shows a part of it")
		}
		endOld := read.turn(noEmit)
		time.Sleep(time.Second)
		if read.Time() != nil || read.Seconds() != 0 {
			t.Fatal("an older list shows only the time since it was read")
		}
		endOld()

		read = &TodoState{}
		_ = json.Unmarshal(data, read)
		read.SetSeconds(saved)
		wantTotal(t, "read again", read, 90*time.Second, false)
		endNew := read.turn(noEmit)
		time.Sleep(10 * time.Second)
		wantTotal(t, "goes on after a restart", read, 100*time.Second, true)
		endNew()
	})
}
