package lab

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// writeReady mints an owner token for this run and writes the ready file:
// a script's way into a held lab (#1197). Written to a temporary name and
// renamed, so a script that sees the file sees all of it.
func (r *Runner) writeReady(ctx context.Context, lab *Lab, path string) error {
	token, err := readyToken(ctx, lab)
	if err != nil {
		return err
	}
	body := FormatReadyEnv(ReadyVars(lab, token))
	tmp, err := os.CreateTemp(filepath.Dir(path), ".lab-ready-*")
	if err != nil {
		return err
	}
	if _, err := tmp.WriteString(body); err != nil {
		tmp.Close()
		os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// readyToken is the credential the ready file carries: a token minted for
// the lab's login, or on a public lab (#3226) the guest's own session, since
// the guest mints no token.
func readyToken(ctx context.Context, lab *Lab) (string, error) {
	if lab.token != "" {
		return lab.token, nil
	}
	if !lab.Spec.Public {
		return mintToken(ctx, lab.client, lab.BaseURL)
	}
	u, err := url.Parse(lab.BaseURL)
	if err != nil {
		return "", err
	}
	for _, c := range lab.client.Jar.Cookies(u) {
		if c.Name == sessionCookie {
			return c.Value, nil
		}
	}
	return "", fmt.Errorf("the guest's sign-in carried no %s session", sessionCookie)
}

// sessionCookie is the server's session cookie, a bearer token a script may
// send as one.
const sessionCookie = "og-session"

// mintToken mints an API token for the lab's login through the API, with
// the session the readiness reads signed in with.
func mintToken(ctx context.Context, c *http.Client, base string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/api/v1/auth/me/tokens",
		strings.NewReader(`{"description":"a script's lab (omniglass lab run --ready-file)","ttl_days":1}`))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	var out struct {
		Token string `json:"token"`
	}
	if err := doJSON(c, req, http.StatusCreated, &out); err != nil {
		return "", fmt.Errorf("mint the ready file's token: %w", err)
	}
	if out.Token == "" {
		return "", fmt.Errorf("mint the ready file's token: the answer carried none")
	}
	return out.Token, nil
}

// ReadyVars are the ready file's variables, in order: how a container on
// the lab's network reaches it (the network, the server's address there, an
// owner token and the login), its containers, the labels a helper container
// carries so the lab's teardown and the reaper treat it as the lab's own,
// and the lab's process.
func ReadyVars(lab *Lab, token string) [][2]string {
	s := lab.Spec
	user, password := Login(s)
	if s.OwnerPassword != "" {
		password = "" // set by the run's owner, who has it; a script has LAB_TOKEN
	}
	labels := OwnedLabels(s)
	pairs := make([]string, 0, len(labels))
	for _, k := range SortedKeys(labels) {
		pairs = append(pairs, k+"="+labels[k])
	}
	// A scale lab (the learner's too, ADR-2863) runs an outpost per site:
	// LAB_OUTPOST is the first site's, the headquarters' a script reads the
	// logs of, and LAB_OUTPOSTS every one, for a script that guards them all.
	outpost := s.Outpost.Container
	var outposts []string
	if outpost != "" {
		outposts = append(outposts, outpost)
	}
	for _, o := range s.Outposts {
		if outpost == "" {
			outpost = o.Container
		}
		outposts = append(outposts, o.Container)
	}
	db, server := s.DB.Container, s.Server.Container
	var sandbox [][2]string
	if sb := s.Sandbox; sb != nil {
		// Every part runs in the one container, and a command run in it runs as
		// a user that holds nothing.
		db, server, outpost, outposts = sb.Box.Container, sb.Box.Container, sb.Box.Container, []string{sb.Box.Container}
		sandbox = [][2]string{
			{"LAB_SANDBOX", sb.Box.Container},
			{"LAB_SANDBOX_USER", SandboxUser},
			{"LAB_RELAY", sb.Relay.Container},
		}
	}
	return append([][2]string{
		{"LAB_PROJECT", s.Project},
		{"LAB_NETWORK", s.Network},
		{"LAB_SERVER_URL", ServerURL},
		{"LAB_HOST_URL", lab.BaseURL},
		{"LAB_TOKEN", token},
		{"LAB_USER", user},
		{"LAB_PASSWORD", password},
		{"LAB_IMAGE", s.Server.Image},
		{"LAB_DSN", DSN},
		{"LAB_DB", db},
		{"LAB_SERVER", server},
		{"LAB_OUTPOST", outpost},
		{"LAB_OUTPOSTS", strings.Join(outposts, " ")},
		{"LAB_LABELS", strings.Join(pairs, " ")},
		{"LAB_OWNER_PID", strconv.Itoa(s.Owner.PID)},
	}, sandbox...)
}

// FormatReadyEnv renders variables as shell assignments a script sources,
// each value single-quoted.
func FormatReadyEnv(vars [][2]string) string {
	var b strings.Builder
	for _, v := range vars {
		fmt.Fprintf(&b, "%s=%s\n", v[0], shellQuote(v[1]))
	}
	return b.String()
}
