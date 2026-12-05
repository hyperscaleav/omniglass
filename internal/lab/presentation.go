package lab

import "fmt"

// How a lab's console renders (#3225, #2314). Lab is the default: the lab
// banner and the simulator's surfaces show. Showcase hides them, so the same
// simulated world reads as a real install. Data, routes and permissions do
// not change between the two.
const (
	PresentationLab      = "lab"
	PresentationShowcase = "showcase"
)

// CheckPresentation refuses a presentation the lab does not know, naming the
// ones it does. Empty is the default (lab).
func CheckPresentation(p string) error {
	switch p {
	case "", PresentationLab, PresentationShowcase:
		return nil
	}
	return fmt.Errorf("no presentation %q; presentations: %s, %s", p, PresentationLab, PresentationShowcase)
}
