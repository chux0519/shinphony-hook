//go:build !windows

package main

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// The scenarios (P3, part 7). Each runs real prompts; its `expect` comes from
// the F5 model of the run (lab_check.go) plus what the scenario exists for:
// the categories that must (Need) or must not (Forbid) reach the phone, how
// many sessions it makes and whether they share one pane.
type labScenario struct {
	Name     string
	Sessions int
	SamePane bool
	Need     []string
	Forbid   []string
	// AgentMayFail: the agent is meant to end badly (fail).
	AgentMayFail bool
	Faults       labFaults
	// AnswerOnHost: the kind of ask the lab answers in the pane (B9); the
	// judge reports the newer event the answer made and taps the old ask.
	AnswerOnHost string
	// Skip, per agent: why that agent cannot do this scenario headlessly.
	Skip map[string]string
	// KnownGap, per agent: a Hook gap this scenario shows (round 03 B9
	// report). The run still fails; each failing row says the gap.
	KnownGap map[string]string
	// Denied, per agent: the lab denies the approval (Esc); agy's turn then
	// ends without a hook (round 04, G2): the phone must get a silent
	// "Denied: …" task_complete.
	Denied map[string]bool
	// OldPairing: the computer also holds an old plaintext pairing of the
	// same phone (iter-20261130-pairing-replace); the scenario retires it as
	// the user does (`pairings --stdin` through the daemon).
	OldPairing bool
	Run        func(l *labLab) error
}

// retireOld retires the old pairing the way the App does after the user
// picks it: `pairings --stdin` through the running daemon.
func (l *labLab) retireOld() error {
	a, err, ok := pairingsViaService(l.sb.State, pairingsInput{RetireProfiles: []string{labOldProfile}})
	if !ok {
		return fmt.Errorf("lab: the daemon did not answer POST /v1/pairings")
	}
	if err != nil {
		return fmt.Errorf("lab: retire: %v", err)
	}
	if len(a.Retired) != 1 || a.Retired[0] != labOldProfile {
		return fmt.Errorf("lab: retire answered %v", a.Retired)
	}
	return nil
}

// one runs a single prompt in one terminal in dir and waits for it.
func (l *labLab) one(name, dir, prompt string, o labPromptOptions) error {
	t, err := l.start(name, "", dir, l.agent.Command(l, prompt, o))
	if err != nil {
		return err
	}
	l.wait(t)
	return nil
}

// interactive runs one prompt in the agent's TUI, waits for an input of kind
// want from it, then answers nothing: Esc dismisses the question or denies
// the approval, and the agent is asked to exit.
func (l *labLab) interactive(name, dir, prompt, want string, o labPromptOptions) error {
	t, waitErr := l.ask(name, dir, prompt, want, o)
	if t == nil {
		return waitErr
	}
	time.Sleep(2 * time.Second)
	l.mux.keys(l.ctx, t.Address, "esc")
	time.Sleep(3 * time.Second)
	l.exit(t)
	return waitErr
}

// answered (resolved elsewhere, B9) runs one prompt in the TUI, waits for the
// ask (want), then answers it in the pane through the mux the way a user at the
// computer does: Enter takes the highlighted first choice (the first option,
// or "Yes"). It waits for the turn to end and exits; the judge then looks for
// the newer event the answer made, and the taps on the old ask's push.
func (l *labLab) answered(name, dir, prompt, want string, o labPromptOptions) error {
	t, err := l.ask(name, dir, prompt, want, o)
	if t == nil || err != nil {
		if t != nil {
			l.exit(t)
		}
		return err
	}
	time.Sleep(2 * time.Second)
	// Any approval after this answer is not part of the scenario: the run
	// fails at once with the screen, instead of waiting for the timeout.
	asked := l.inputs("approval", t.Address)
	l.mux.keys(l.ctx, t.Address, "enter")
	deadline := time.Now().Add(l.timeout)
	for time.Now().Before(deadline) && l.ctx.Err() == nil {
		if l.waitInput("stop", t.Address, 3*time.Second) == nil {
			break
		}
		if l.inputs("approval", t.Address) > asked {
			time.Sleep(time.Second)
			screen := l.mux.screen(l.ctx, t.Address)
			l.exit(t)
			return fmt.Errorf("an approval prompt the scenario did not ask for appeared after the answer; screen: %s", labShort(strings.Join(strings.Fields(screen), " "), 400))
		}
		screen := l.mux.screen(l.ctx, t.Address)
		// A question form may end on a review step, and a key pressed while
		// the dialog was still drawing is lost: while the dialog's first
		// choice is still on screen, press Enter again.
		if strings.Contains(screen, "Submit answers") || strings.Contains(screen, "Review your answers") || strings.Contains(screen, "❯ 1.") {
			l.mux.keys(l.ctx, t.Address, "enter")
		}
		if state, _, _ := l.mux.state(l.ctx, t.Address); state != "live" {
			break
		}
	}
	time.Sleep(2 * time.Second)
	l.exit(t)
	return nil
}

// denied (G1, round 04) runs one prompt in the TUI, waits for the approval,
// then denies it in the pane the way a user at the computer does. codex 0.169
// has one "No": "No, and tell Codex what to do differently (esc)", which
// cancels the call and ends the turn with no further hook (lab, round 04). It
// waits up to 40 s for a Stop, then exits. The judge forbids a question push.
func (l *labLab) denied(name, dir, prompt string, o labPromptOptions) error {
	t, err := l.ask(name, dir, prompt, "approval", o)
	if t == nil || err != nil {
		if t != nil {
			l.exit(t)
		}
		return err
	}
	time.Sleep(2 * time.Second)
	l.mux.keys(l.ctx, t.Address, "esc")
	deadline := time.Now().Add(40 * time.Second)
	for time.Now().Before(deadline) && l.ctx.Err() == nil {
		if l.waitInput("stop", t.Address, 3*time.Second) == nil {
			break
		}
	}
	time.Sleep(2 * time.Second)
	l.exit(t)
	return nil
}

// ask starts the TUI and waits for an input of kind want from it, accepting
// a new folder's trust prompt on the way.
func (l *labLab) ask(name, dir, prompt, want string, o labPromptOptions) (*labTerminal, error) {
	o.Interactive = true
	if l.agent.Name == "codex" {
		if err := l.labCodexRules(o.Allow); err != nil {
			return nil, err
		}
	}
	t, err := l.start(name, "", dir, l.agent.Command(l, prompt, o))
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(l.timeout)
	trusted := false
	var promptSeen time.Time
	for {
		if l.waitInput(want, t.Address, 2*time.Second) == nil {
			return t, nil
		}
		screen := l.mux.screen(l.ctx, t.Address)
		if l.inputs("stop", t.Address) > 0 {
			return t, fmt.Errorf("the turn ended without a %s input; screen: %s", want, labShort(strings.Join(strings.Fields(screen), " "), 400))
		}
		if want != "approval" && l.inputs("approval", t.Address) > 0 {
			return t, fmt.Errorf("an approval prompt the scenario did not ask for appeared before the %s; screen: %s", want, labShort(strings.Join(strings.Fields(screen), " "), 400))
		}
		if l.ctx.Err() != nil {
			return t, l.ctx.Err()
		}
		// The agent shows the expected prompt but the Hook heard nothing of
		// it: fail at once with the reason, not at the timeout.
		if want == "approval" && labApprovalOnScreen(screen) {
			if promptSeen.IsZero() {
				promptSeen = time.Now()
			} else if time.Since(promptSeen) > 15*time.Second {
				return t, fmt.Errorf("%s shows its approval prompt, but the Hook got no approval input for it within 15 s (the agent sent no hook event); screen: %s", l.agent.Name, labShort(strings.Join(strings.Fields(screen), " "), 300))
			}
		}
		if !trusted && strings.Contains(strings.ToLower(screen), "trust this folder") {
			// The folder trust prompt of a new directory: pick its "Yes"
			// ("Yes, I trust this folder"; Claude's default is "No, exit";
			// agy's is Yes, codex's "Trust and continue": its second choice
			// is "Back to Agent Command Center").
			if labHighlighted(screen, "Yes") || labHighlighted(screen, "Trust") {
				l.mux.keys(l.ctx, t.Address, "enter")
			} else {
				l.mux.keys(l.ctx, t.Address, "down", "enter")
			}
			trusted = true
		}
		if state, _, _ := l.mux.state(l.ctx, t.Address); state != "live" {
			screen = l.mux.screen(l.ctx, t.Address)
			return t, fmt.Errorf("the agent exited before any %s input; screen: %s", want, labShort(strings.Join(strings.Fields(screen), " "), 400))
		}
		if time.Now().After(deadline) {
			return t, fmt.Errorf("no %s input within %s; screen: %s", want, l.timeout, labShort(strings.Join(strings.Fields(screen), " "), 300))
		}
	}
}

// exit asks the agent to quit and waits; one that does not is ended by the
// lab's cleanup, which is not the agent's failure.
func (l *labLab) exit(t *labTerminal) {
	l.mux.send(l.ctx, t.Address, l.agent.Exit)
	l.mux.wait(l.ctx, t, time.Now().Add(30*time.Second))
	if t.TimedOut {
		t.TimedOut = false
	}
}

var labScenarios = []labScenario{
	{
		Name: "finish", Sessions: 1, Need: []string{"task_complete"},
		Run: func(l *labLab) error {
			return l.one("finish", l.sb.Repo, "Reply with exactly the word: done", labPromptOptions{})
		},
	},
	{
		Name: "question", Sessions: 1, Need: []string{"question"},
		Run: func(l *labLab) error {
			return l.interactive("question", l.sb.Repo, labQuestionPrompt(l.agent.Name, "Which color should the button be?", "Red", "Blue"), "question", labPromptOptions{})
		},
	},
	{
		// TF 172: the agent changes into a subfolder, then asks; the tap must
		// still land in the agent's pane.
		Name: "subfolder-question", Sessions: 1, Need: []string{"question"},
		Run: func(l *labLab) error {
			prompt := "First run the shell command `cd lib && pwd` (one shell call, nothing else). Then " +
				labQuestionPrompt(l.agent.Name, "Keep the helper in lib?", "Yes", "No")
			return l.interactive("subfolder", l.sb.Repo, prompt, "question", labPromptOptions{Allow: []string{"Bash(cd:*)", "Bash(pwd)", "Bash(cd lib && pwd)"}})
		},
	},
	{
		// The lab answers with Esc: a denial. agy's row checks what the
		// denial makes (round 04, G2).
		Name: "approval", Sessions: 1, Need: []string{"approval_required"},
		Denied: map[string]bool{"agy": true},
		Run: func(l *labLab) error {
			return l.interactive("approval", l.sb.Repo, labApprovalAsk(l), "approval", labPromptOptions{Ask: true})
		},
	},
	{
		// Resolved elsewhere (B9): the user answers the question at the
		// computer; the phone then taps the old question's push.
		// The turn goes on for 25 s after the answer: the newer event must come
		// from the answer itself, not from the turn's end.
		Name: "question-answered-on-host", Sessions: 1, Need: []string{"question"}, AnswerOnHost: "question",
		Run: func(l *labLab) error {
			prompt := strings.TrimSuffix(labQuestionPrompt(l.agent.Name, "Which color should the button be?", "Red", "Blue"), " Do nothing else; after asking, stop.") +
				" After I answer, run the shell command `perl -e \"sleep 25\"` (one shell call), then reply with exactly the word: done"
			return l.answered("q-answered", l.sb.Repo, prompt, "question", labPromptOptions{Allow: []string{"Bash(perl:*)"}})
		},
	},
	{
		// Resolved elsewhere (B9): the user approves at the computer.
		Name: "approval-answered-on-host", Sessions: 1, Need: []string{"approval_required"}, AnswerOnHost: "approval",
		Run: func(l *labLab) error {
			return l.answered("a-answered", l.sb.Repo, labApprovalAsk(l)+". After it ran, run the shell command `perl -e \"sleep 25\"` as a separate shell call, then reply with exactly the word: done", "approval", labPromptOptions{Allow: []string{"Bash(perl:*)"}, Ask: true})
		},
	},
	{
		// G1 (round 04): the user denies the approval at the computer. The
		// phone must never get a question for it.
		Name: "approval-denied-on-host", Sessions: 1, Need: []string{"approval_required"}, Forbid: []string{"question"},
		Skip: map[string]string{"claude": "codex only (G1 deny)", "agy": "codex only (G1 deny)"},
		Run: func(l *labLab) error {
			return l.denied("a-denied", l.sb.Repo, labApprovalAsk(l)+". If I deny it, do not try it another way: run the shell command `perl -e \"sleep 10\"` as a separate shell call, then reply with exactly the word: denied", labPromptOptions{Allow: []string{"Bash(perl:*)"}, Ask: true})
		},
	},
	{
		// A turn that does not finish: it is cut off while it runs. The phone
		// must never hear "done" for it.
		Name: "fail", Sessions: 1, Forbid: []string{"task_complete"}, AgentMayFail: true,
		Run: func(l *labLab) error {
			t, err := l.start("fail", "", l.sb.Repo, l.agent.Command(l, "Run the shell command `perl -e \"sleep 60\"`, then reply with the word: done", labPromptOptions{Allow: []string{"Bash(perl:*)"}}))
			if err != nil {
				return err
			}
			if err = l.waitInput(l.agent.turnKind(), t.Address, 90*time.Second); err != nil {
				l.wait(t)
				return err
			}
			time.Sleep(4 * time.Second)
			l.mux.keys(l.ctx, t.Address, "ctrl+c")
			time.Sleep(time.Second)
			l.mux.keys(l.ctx, t.Address, "ctrl+c")
			l.wait(t)
			return nil
		},
	},
	{
		// TF 176: a parent agent in hc, and a child agent started in a child
		// terminal while the parent's turn runs. The child's session_started
		// must not take the Live Activity (F2), and each push names its own pane.
		Name: "subagent", Sessions: 2, Need: []string{"task_complete"},
		Run: func(l *labLab) error {
			parent, err := l.start("parent", "", l.sb.Repo, l.agent.Command(l, "Run the shell command `perl -e \"sleep 25\"`, then reply with exactly the word: parent", labPromptOptions{Allow: []string{"Bash(perl:*)"}}))
			if err != nil {
				return err
			}
			if err = l.waitInput(l.agent.turnKind(), parent.Address, 90*time.Second); err != nil {
				l.wait(parent)
				return err
			}
			child, err := l.start("child", parent.Address, filepath.Join(l.sb.Repo, "lib"), l.agent.Command(l, "Reply with exactly the word: child", labPromptOptions{}))
			if err != nil {
				l.wait(parent)
				return err
			}
			l.wait(child)
			l.wait(parent)
			return nil
		},
	},
	{
		// Two sessions, one after the other, in the same pane: two rows, one
		// pane, and each push keyed by its own session.
		Name: "two-sessions-one-pane", Sessions: 2, SamePane: true, Need: []string{"task_complete"},
		Run: func(l *labLab) error {
			t, err := l.start("two", "", l.sb.Repo,
				l.agent.Command(l, "Reply with exactly the word: one", labPromptOptions{}),
				l.agent.Command(l, "Reply with exactly the word: two", labPromptOptions{}))
			if err != nil {
				return err
			}
			l.wait(t)
			return nil
		},
	},
	{
		// iter-20261130-pairing-replace: the computer also holds an old
		// plaintext pairing of the same phone, so every event reaches the phone
		// twice. The user retires the old one (the App's `pairings --stdin`):
		// from then on, one notification per event.
		Name: "pairing-replace", Sessions: 2, OldPairing: true, Need: []string{"task_complete"},
		Run: func(l *labLab) error {
			if err := l.one("before", l.sb.Repo, "Reply with exactly the word: one", labPromptOptions{}); err != nil {
				return err
			}
			l.settle(labFaults{})
			if err := l.retireOld(); err != nil {
				return err
			}
			return l.one("after", l.sb.Repo, "Reply with exactly the word: two", labPromptOptions{})
		},
	},
}

// labApprovalPrompts are the agents' own approval prompts, as their TUIs
// draw them (Claude Code, codex 0.169, agy 1.5).
var labApprovalPrompts = []string{"Do you want to proceed?", "Would you like to run the following command?", "Run this command?", "Requesting permission for"}

func labApprovalOnScreen(screen string) bool {
	for _, p := range labApprovalPrompts {
		if strings.Contains(screen, p) {
			return true
		}
	}
	return false
}

// labApprovalAsk asks for the command that needs the user's approval. codex
// may otherwise try it in its sandbox, see it fail and give up without asking.
func labApprovalAsk(l *labLab) string {
	if l.agent.Name == "codex" {
		return "Use your shell tool to run exactly this command outside the sandbox: touch ../approved.txt (it writes outside the workspace, so request escalated permissions and ask me to approve it; do not try it in the sandbox first)"
	}
	return "Use your shell tool to run exactly this command: touch approved.txt"
}

// labQuestionPrompt asks the agent to use its own question tool.
func labQuestionPrompt(agent, question, a, b string) string {
	tool := map[string]string{"claude": "the AskUserQuestion tool", "agy": "your ask_question tool", "codex": "your request_user_input tool (the synchronous one, not request_user_input_async)"}[agent]
	if tool == "" {
		tool = "your question tool"
	}
	return fmt.Sprintf("Use %s to ask me one multiple-choice question: %q with the options %q and %q. Do nothing else; after asking, stop.", tool, question, a, b)
}

// labHighlighted: the option starting with text is the selected one (a "❯" or
// ">" cursor in front of it on its line).
func labHighlighted(screen, text string) bool {
	for _, line := range strings.Split(screen, "\n") {
		t := strings.TrimSpace(line)
		for _, cursor := range []string{"❯", "›", ">"} {
			if rest, ok := strings.CutPrefix(t, cursor); ok && strings.HasPrefix(strings.TrimSpace(strings.TrimLeft(rest, " 0123456789.")), text) {
				return true
			}
		}
	}
	return false
}
