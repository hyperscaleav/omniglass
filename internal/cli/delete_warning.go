package cli

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

// takesHistory is the deletes that take history from other components and
// systems with them (#3820): a component's, and an outpost's for its platform
// component. Each has a :previewDelete beside it.
var takesHistory = regexp.MustCompile(`^/api/v1/(component|outpost)s/[^/]+$`)

var errNotDeleted = errors.New("not deleted")

// warnOfHistory says, before a delete, how many components and systems lose
// history with it, and how many systems it leaves with an empty slot (#3756), on
// stderr. A person at a terminal is asked whether to go on;
// a script is told and goes on, as it did before. Any other command, and a
// delete that takes nothing, passes with nothing said. A preview the server
// refuses, or one that says the delete would be, is left to the delete: its own
// refusal gives the reason, and there is nothing to ask.
func warnOfHistory(cmd *cobra.Command, method, path string) error {
	m := takesHistory.FindStringSubmatch(path)
	if method != http.MethodDelete || m == nil {
		return nil
	}
	res, err := clientFromCmd(cmd).Do(cmd.Context(), http.MethodGet, path+":previewDelete", nil)
	if err != nil {
		return err
	}
	var lost struct {
		Components int `json:"components_losing_history"`
		Systems    int `json:"systems_losing_history"`
		EmptySlots int `json:"systems_with_empty_slot"`
		Refusal    string
	}
	if !res.OK() || json.Unmarshal(res.Body, &lost) != nil || lost.Components+lost.Systems+lost.EmptySlots == 0 || lost.Refusal != "" {
		return nil
	}
	fmt.Fprintln(cmd.ErrOrStderr(), historyWarning(lost.Components, lost.Systems, lost.EmptySlots, m[1]))
	if !asksAPerson(cmd.InOrStdin()) {
		return nil
	}
	fmt.Fprintf(cmd.ErrOrStderr(), "Delete the %s? [y/N] ", m[1])
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	if a := strings.ToLower(strings.TrimSpace(line)); a != "y" && a != "yes" {
		return errNotDeleted
	}
	return nil
}

// asksAPerson is whether a command's input is a terminal, or input a caller set
// in its place, and not a pipe or a file with no one to answer.
func asksAPerson(in io.Reader) bool {
	f, ok := in.(*os.File)
	if !ok {
		return true
	}
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// historyWarning is what is said before such a delete, in the console's words
// (web/src/lib/delete_warning.ts).
func historyWarning(components, systems, emptySlots int, kind string) string {
	count := func(n int, one string) string {
		if n == 1 {
			return "1 " + one
		}
		return fmt.Sprintf("%d %ss", n, one)
	}
	var who []string
	if components > 0 {
		who = append(who, count(components, "other component"))
	}
	if systems > 0 {
		who = append(who, count(systems, "system"))
	}
	have := "have"
	if emptySlots == 1 {
		have = "has"
	}
	empty := fmt.Sprintf("%s %s a slot left empty", count(emptySlots, "system"), have)
	if len(who) == 0 {
		return empty + " if you delete this."
	}
	if emptySlots > 0 {
		empty = " " + empty + "."
	} else {
		empty = ""
	}
	loses := "lose"
	if components+systems == 1 {
		loses = "loses"
	}
	return fmt.Sprintf("%s %s history if you delete this. Everything this %s reported about them goes with it.%s To keep that history, end the relationships and keep this %s.",
		strings.Join(who, " and "), loses, kind, empty, kind)
}
