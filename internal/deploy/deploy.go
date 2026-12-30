// Package deploy manages the files shared by the host installers and Compose.
package deploy

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var release = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)-alpha\.(0|[1-9][0-9]*)$`)

type options struct {
	dir, id, role, version         string
	passwordStdin                  bool
	mtlsDir                        string
	bind, host, importDir, profile string
	control, data                  int
}

// Run reports only non-secret deployment metadata. The host checks volumes and
// controls stdin echo, mount permissions and service restarts.
func Run(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("expected deployment command")
	}
	cmd := args[0]
	var o options
	f := flag.NewFlagSet(cmd, flag.ContinueOnError)
	f.SetOutput(io.Discard) // flag errors can contain a pasted secret
	f.StringVar(&o.dir, "dir", "", "mounted configuration directory")
	f.StringVar(&o.id, "id", "", "expected deployment identity")
	if cmd == "init" {
		f.BoolVar(&o.passwordStdin, "password-stdin", false, "read the initial admin password from stdin")
		f.StringVar(&o.profile, "profile", "", "trusted Node Connection Profile")
	}
	if cmd == "init" || cmd == "remote" {
		f.StringVar(&o.bind, "bind", "", "private interface IP")
		f.StringVar(&o.host, "host", "", "advertised hostname")
		f.IntVar(&o.control, "control-port", 2078, "published gRPC port")
		f.IntVar(&o.data, "data-port", 2081, "published HTTPS data port")
	}
	if cmd == "init" || cmd == "remote" || cmd == "renew" {
		f.StringVar(&o.importDir, "import-dir", "", "mounted directory containing ca.crt, server.crt and server.key")
	}
	if cmd == "init" || cmd == "remote" || cmd == "mtls" {
		f.StringVar(&o.mtlsDir, "mtls-dir", "", "mounted directory containing client-ca.crt and node client identity")
	}
	switch cmd {
	case "token", "remote", "renew", "export", "mtls":
	case "init", "check":
		f.StringVar(&o.role, "role", "", "deployment role")
		f.StringVar(&o.version, "version", "", "release version")
	default:
		return errors.New("unknown deployment command")
	}
	if f.Parse(args[1:]) != nil || f.NArg() != 0 || o.dir == "" {
		return errors.New("invalid arguments: provide --dir and pass secrets only on stdin")
	}
	if cmd == "init" && (o.role != "standalone" && o.role != "panel" && o.role != "node" || !release.MatchString(o.version)) {
		return errors.New("init requires --role standalone|panel|node and an Alpha --version")
	}
	if o.role == "node" && (o.bind != "" || o.passwordStdin) || o.role != "node" && o.profile != "" {
		return errors.New("only nodes accept --profile; only deployments with Panel accept --bind or --password-stdin")
	}
	if cmd == "init" && o.bind == "" && (o.host != "" || o.importDir != "" || o.control != 2078 || o.data != 2081) {
		return errors.New("remote settings require an explicit --bind")
	}
	if cmd != "check" {
		lock := filepath.Join(o.dir, ".writer")
		if err := os.Mkdir(lock, 0700); err != nil {
			return fmt.Errorf("cannot lock configuration; after an interruption verify no writer is running before removing .writer: %w", err)
		}
		defer os.Remove(lock)
	}
	var c config
	var err error
	newDeployment := cmd == "init" && o.id == "" && fresh(o.dir)
	if newDeployment {
		c, err = o.initial(stdin)
		if err != nil {
			return err
		}
	} else {
		c, err = load(o.dir)
		if err != nil {
			return err
		}
		if o.id != "" && o.id != c["COMPOSE_PROJECT_NAME"] || o.role != "" && o.role != c["SIMULSYS_ROLE"] || o.version != "" && o.version != c["SIMULSYS_VERSION"] {
			return errors.New("deployment identity, role or version conflict: use the matching configuration and bundle")
		}
		if o.passwordStdin {
			return errors.New("already initialized; change the password in Panel or restart without --password-stdin")
		}
		if cmd == "init" && o.bind != "" && c["SIMULSYS_REMOTE"] != "true" {
			return errors.New("already initialized; use remote to enable remote access in place")
		}
	}
	client, clientKey, err := o.clientIdentity(c, cmd)
	if err != nil {
		return err
	}
	if c["SIMULSYS_ROLE"] == "node" {
		if cmd == "renew" || cmd == "remote" || cmd == "export" {
			return errors.New("manage remote certificates and export profiles on Panel, not on a node")
		}
		if newDeployment || o.profile != "" {
			if err := o.importProfile(c, stdin); err != nil {
				return err
			}
		}
	}
	var previous []byte
	if cmd == "token" || cmd == "renew" || cmd == "mtls" || cmd == "remote" && c["SIMULSYS_REMOTE"] != "true" {
		previous = c.encode()
	}
	certs, err := o.certificate(cmd, c)
	if err != nil {
		return err
	}
	if o.mtlsDir != "" && (cmd == "mtls" || c["SIMULSYS_MTLS_DIR"] == "") {
		if c["SIMULSYS_REMOTE"] != "true" {
			return errors.New("mTLS requires remote access")
		}
		if err := o.installClient(c, client, clientKey); err != nil {
			return err
		}
	}
	if cmd == "export" {
		if err := exportProfile(o.dir, c, certs); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Transfer node-profile.json through a trusted channel; issue a separate 15-minute token for each node.")
	}
	if cmd == "token" {
		if c["SIMULSYS_ROLE"] == "panel" {
			return errors.New("a Panel-only deployment cannot enroll a node")
		}
		token, err := enrollmentToken(stdin)
		if err != nil {
			return err
		}
		c["SIMULSYS_ENROLLMENT_TOKEN"] = token
	}
	if newDeployment {
		if err := publish(o.dir, idFile, []byte(c["COMPOSE_PROJECT_NAME"]+"\n")); err != nil {
			return err
		}
		if err := publish(o.dir, envFile, c.encode()); err != nil {
			return err
		}
	} else if previous != nil {
		if err := replace(o.dir, previous, c); err != nil {
			return err
		}
		fmt.Fprintln(stdout, "Previous configuration: deployment.env.bak; recreate affected services to load the new settings.")
	}
	fmt.Fprintf(stdout, "project=%s role=%s version=%s remote=%s\n", c["COMPOSE_PROJECT_NAME"], c["SIMULSYS_ROLE"], c["SIMULSYS_VERSION"], c["SIMULSYS_REMOTE"])
	if client.ca != nil {
		fmt.Fprintf(stdout, "client_ca_expires=%s\n", client.ca.NotAfter.UTC().Format(time.RFC3339))
		if len(client.chain) > 0 {
			fmt.Fprintf(stdout, "client_expires=%s\n", client.chain[0].NotAfter.UTC().Format(time.RFC3339))
		}
	}
	if certs.ca != nil {
		fmt.Fprintf(stdout, "ca_expires=%s\n", certs.ca.NotAfter.UTC().Format(time.RFC3339))
		if len(certs.chain) > 0 {
			fmt.Fprintf(stdout, "server_expires=%s\n", certs.chain[0].NotAfter.UTC().Format(time.RFC3339))
		}
	}
	if c["SIMULSYS_ROLE"] != "node" {
		fmt.Fprintln(stdout, "Initial admin password: SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD in deployment.env")
	}
	if c["SIMULSYS_ROLE"] != "panel" {
		fmt.Fprintln(stdout, "If enrollment expires before first registration, issue a new 15-minute token in Panel and use token with stdin. Keep the node credential volume.")
	}
	return nil
}

func (o options) initial(stdin io.Reader) (config, error) {
	var id [12]byte
	rand.Read(id[:])
	c := config{
		"COMPOSE_PROJECT_NAME": fmt.Sprintf("simulsys-%x", id),
		"SIMULSYS_ROLE":        o.role,
		"SIMULSYS_VERSION":     o.version,
		"SIMULSYS_REMOTE":      "false",
	}
	if o.role == "node" {
		return c, nil
	}
	c["POSTGRES_PASSWORD"] = secret()
	c["SIMULSYS_DATA_TOKEN_SECRET"] = secret()
	c["SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN"] = "sim_enroll_" + secret()
	c["INTERNAL_DATA_BASE_URL"] = "http://panel:2077"
	if o.passwordStdin {
		password, err := line(stdin)
		if err != nil || len(password) < 8 || !utf8.ValidString(password) || strings.TrimSpace(password) == "" || strings.ContainsAny(password, "'\\") || strings.IndexFunc(password, unicode.IsControl) >= 0 {
			return nil, errors.New("enter an admin password of 8–1024 UTF-8 bytes without controls, single quotes or backslashes")
		}
		c["SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD"] = password
	} else {
		c["SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD"] = secret()
	}
	if o.role == "standalone" {
		c["SIMULSYS_PANEL_ADDR"] = "panel:2078"
		c["SIMULSYS_ENROLLMENT_TOKEN"] = c["SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN"]
	}
	return c, nil
}

func line(stdin io.Reader) (string, error) {
	data, err := io.ReadAll(io.LimitReader(stdin, 1027))
	s := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if err != nil || len(s) > 1024 || strings.ContainsAny(s, "\r\n") {
		return "", errors.New("expected a single line on stdin")
	}
	return s, nil
}

func enrollmentToken(stdin io.Reader) (string, error) {
	token, err := line(stdin)
	raw, ok := strings.CutPrefix(token, "sim_enroll_")
	decoded, decodeErr := base64.RawURLEncoding.Strict().DecodeString(raw)
	if err != nil || !ok || decodeErr != nil || len(decoded) != 32 {
		return "", errors.New("invalid Enrollment Token: issue a new 15-minute single-use token in Panel and pass it on stdin")
	}
	return token, nil
}

func secret() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}
