package bus

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/nats-io/nats-server/v2/server"
)

// ClusterConfig is how a server's embedded bus node joins the others (#3267):
// it listens for routes on Host:Port, dials Routes (each another node's route
// address, or one seed such as a headless Service that resolves to them all),
// and advertises Advertise to its peers. Every route presents Secret, and a
// node accepts only routes that present it, so reaching the route port is not
// enough to join. A zero Port means no cluster: one bus node, as before.
type ClusterConfig struct {
	Name      string
	Host      string
	Port      int
	Routes    []string
	Advertise string
	Secret    string
}

// routeUser is the user every route authenticates as; the secret is its
// password.
const routeUser = "omniglass-route"

// defaultClusterName names the cluster when none is configured.
const defaultClusterName = "omniglass"

// Clustered reports whether the node joins a cluster.
func (c ClusterConfig) Clustered() bool { return c.Port != 0 }

// validate checks the cluster settings against the node name and the replica
// count the bus's streams and buckets are created with. Replicas zero means
// one.
func (c ClusterConfig) validate(node string, replicas int) error {
	if replicas == 0 {
		replicas = 1
	}
	if replicas != 1 && replicas != 3 && replicas != 5 {
		return fmt.Errorf("bus replicas %d: must be 1, 3 or 5 (JetStream needs a majority of an odd count)", replicas)
	}
	if !c.Clustered() {
		if replicas > 1 {
			return fmt.Errorf("bus replicas %d on a single bus member: replicas above 1 need a cluster", replicas)
		}
		return nil
	}
	var errs []error
	if strings.TrimSpace(node) == "" {
		errs = append(errs, errors.New("a clustered bus member needs a stable, unique name (OMNIGLASS_SERVER_NAME)"))
	}
	if c.Secret == "" {
		errs = append(errs, errors.New("a clustered bus needs the cluster secret: without it anyone who reaches the route port could join"))
	}
	if len(c.Routes) == 0 {
		errs = append(errs, errors.New("a clustered bus needs routes: the other members' route addresses, or one seed that resolves to them"))
	}
	if _, err := c.routeURLs(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// options is the node's cluster options and the routes it dials, each
// carrying the secret.
func (c ClusterConfig) options() (server.ClusterOpts, []*url.URL, error) {
	routes, err := c.routeURLs()
	if err != nil {
		return server.ClusterOpts{}, nil, err
	}
	name := c.Name
	if name == "" {
		name = defaultClusterName
	}
	return server.ClusterOpts{
		Name:      name,
		Host:      c.Host,
		Port:      c.Port,
		Advertise: c.Advertise,
		Username:  routeUser,
		Password:  c.Secret,
	}, routes, nil
}

// routeURLs parses the routes, defaulting the scheme to nats-route and
// putting the secret in each.
func (c ClusterConfig) routeURLs() ([]*url.URL, error) {
	var out []*url.URL
	for _, r := range c.Routes {
		r = strings.TrimSpace(r)
		if r == "" {
			continue
		}
		if !strings.Contains(r, "://") {
			r = "nats-route://" + r
		}
		u, err := url.Parse(r)
		if err != nil || u.Host == "" {
			return nil, fmt.Errorf("bus route %q: not a host:port or nats-route:// URL", routeWithoutUserinfo(r))
		}
		if u.Port() == "" {
			return nil, fmt.Errorf("bus route %q: needs a port (host:port); nats-server has no default route port", u.Host)
		}
		u.Scheme = "nats-route"
		u.User = url.UserPassword(routeUser, c.Secret)
		out = append(out, u)
	}
	return out, nil
}

// routeWithoutUserinfo drops any user:password@ from a route an operator
// typed, so an error never echoes a credential.
func routeWithoutUserinfo(r string) string {
	scheme := ""
	if i := strings.Index(r, "://"); i >= 0 {
		scheme, r = r[:i+3], r[i+3:]
	}
	if i := strings.LastIndex(r, "@"); i >= 0 {
		r = r[i+1:]
	}
	return scheme + r
}

// NoClientAdvertise, as Config.ClientAdvertise, stops the node gossiping any
// client address: outposts that reach the bus through one load-balanced
// address cannot reach the nodes' own addresses, and trying them first would
// only slow every reconnect.
const NoClientAdvertise = "none"

// clientAdvertise is the address the node gossips, empty for its bound one
// or for none.
func clientAdvertise(v string) string {
	if v == NoClientAdvertise {
		return ""
	}
	return v
}
