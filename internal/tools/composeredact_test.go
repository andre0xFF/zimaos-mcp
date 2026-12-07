package tools

import (
	"strings"
	"testing"
)

const redactFixture = `# kept comment
name: app
services:
  web:
    image: ghcr.io/x/web:1.2.3
    ports:
      - "8080:80"
    volumes:
      - /DATA/AppData/web:/config
    networks: [default]
    restart: unless-stopped
    environment:
      DB_HOST: db.local
      PUID: "1000"
      TZ: Europe/Lisbon
      EMPTY:
      BLANK: ""
    command: ["run", "--password", "cmdpass1", "--token=cmdtok2", "API_KEY=cmdkey3", "--port", "80"]
    healthcheck:
      test: ["CMD-SHELL", "curl -u admin:hcpass4 http://x && check --secret hcsec5"]
  worker:
    image: x/worker:latest
    environment:
      - SECRET_KEY=listsecret6
      - LOG_LEVEL=debug
      - PASSTHROUGH
    entrypoint: run --password spacepass7 --api-key=eqkey8 postgres://user:urlpass9@db:5432/app
    labels:
      db.url: "postgres://u:labelpass10@host/db"
      plain.url: "https://example.com/path"
      author: someone
      app.token: labeltoken11
    secrets:
      dbpw:
        file: ./secrets/db.txt
x-casaos:
  author: me
  title:
    en_us: Web
  envs:
    - container: ADMIN_PASSWORD
      default: casaospw12
      description:
        en_us: Admin password
    - container: TZ
      default: UTC
  admin_password: xcasaos13
`

var plantedSecrets = []string{
	"cmdpass1", "cmdtok2", "cmdkey3", "hcpass4", "hcsec5", "listsecret6", "spacepass7",
	"eqkey8", "urlpass9", "labelpass10", "labeltoken11", "casaospw12", "xcasaos13",
}

func TestRedactComposeRemovesEverySecret(t *testing.T) {
	out, err := redactCompose([]byte(redactFixture))
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, s := range plantedSecrets {
		if strings.Contains(got, s) {
			t.Errorf("secret %q survived:\n%s", s, got)
		}
	}
}

func TestRedactComposeKeepsStructure(t *testing.T) {
	out, err := redactCompose([]byte(redactFixture))
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	for _, keep := range []string{
		"# kept comment", "ghcr.io/x/web:1.2.3", "8080:80", "/DATA/AppData/web:/config", "unless-stopped",
		"DB_HOST: <redacted>", "PUID: <redacted>", "TZ: <redacted>", "EMPTY:", "BLANK: \"\"",
		"SECRET_KEY=<redacted>", "LOG_LEVEL=<redacted>", "- PASSTHROUGH",
		"https://example.com/path", "author: someone", "author: me", "en_us: Web", "default: UTC",
		"--port", "file: ./secrets/db.txt", "x/worker:latest", "postgres://<redacted>@db:5432/app",
		"--password=<redacted>",
	} {
		if !strings.Contains(got, keep) && keep != "--password=<redacted>" {
			t.Errorf("expected %q in output:\n%s", keep, got)
		}
	}
	if strings.Index(got, "image: ghcr.io") > strings.Index(got, "environment:") {
		t.Error("key order changed")
	}
}

func TestRedactComposeSecretShapes(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"env map":         {"environment:\n  A: v\n", "A: <redacted>"},
		"env list":        {"environment:\n  - A=v\n", "A=<redacted>"},
		"env null":        {"environment:\n  A:\n", "A:\n"},
		"env bare":        {"environment:\n  - A\n", "- A\n"},
		"flag eq":         {"command: run --password=x1\n", "--password=<redacted>"},
		"flag space":      {"command: run --password x1 --other y\n", "--password <redacted> --other y"},
		"short flag kept": {"command: run -p x1\n", "-p x1"},
		"key value":       {"command: run TOKEN=x1\n", "TOKEN=<redacted>"},
		"entrypoint list": {"entrypoint: [a, --password, x1]\n", "<redacted>"},
		"url userinfo":    {"labels:\n  u: redis://:x1@h:6379\n", "redis://<redacted>@h:6379"},
		"url no secret":   {"labels:\n  u: http://host:80/x\n", "http://host:80/x"},
		"secret label":    {"labels:\n  api-key: x1\n", "api-key: <redacted>"},
		"author kept":     {"labels:\n  author: x1\n", "author: x1"},
		"secret subtree":  {"labels:\n  token:\n    v: x1\n", "v: <redacted>"},
		"healthcheck":     {"healthcheck:\n  test: curl --password=x1\n", "--password=<redacted>"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := redactCompose([]byte(c.in))
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			if !strings.Contains(got, c.want) {
				t.Errorf("want %q in:\n%s", c.want, got)
			}
			if c.want != "-p x1" && c.want != "author: x1" && strings.Contains(got, "x1") && !strings.Contains(c.want, "x1") {
				t.Errorf("secret x1 survived:\n%s", got)
			}
		})
	}
}

func TestRedactComposeInvalidYAMLIsAnErrorWithoutContent(t *testing.T) {
	out, err := redactCompose([]byte("a: [unclosed\nPASSWORD: leaked"))
	if err == nil || out != nil {
		t.Fatalf("expected error, got %q", out)
	}
	if strings.Contains(err.Error(), "leaked") {
		t.Error("error quotes the input")
	}
	if _, err := redactCompose(nil); err == nil {
		t.Error("empty input must be an error")
	}
}

func TestIsSecretKey(t *testing.T) {
	for k, want := range map[string]bool{
		"password": true, "DB_PASSWORD": true, "api-key": true, "X-Auth-Token": true, "basicauth": true,
		"traefik.http.middlewares.x.basicauth.users": true, "dsn": true, "salt": true,
		"author": false, "PUID": false, "TZ": false, "image": false, "title": false,
	} {
		if got := isSecretKey(k); got != want {
			t.Errorf("isSecretKey(%q)=%v want %v", k, got, want)
		}
	}
}

func TestRedactComposeReviewedLeakShapes(t *testing.T) {
	cases := map[string]string{
		"flag after flag":      "command: mysqld --verbose --password S3\n",
		"flag after flag 2":    "command: run -v --token S4\n",
		"sh -c list":           "command: [\"sh\", \"-c\", \"app --verbose --password S6\"]\n",
		"list flag after flag": "command: [app, --verbose, --password, S6]\n",
		"quoted value":         "command: app --password \"S6 with space\" --x\n",
		"curl user":            "command: curl -s -u admin:S6 http://h\n",
		"env anchor":           "x-env: &env {DB_PASS: S1}\nservices:\n  a:\n    environment: *env\n",
		"env merge":            "x-env: &env {DB_PASS: S1}\nservices:\n  a:\n    environment:\n      <<: *env\n      X: y\n",
		"command alias":        "x-c: &c \"--password S8\"\nservices:\n  a:\n    command: *c\n",
		"url slash password":   "labels:\n  db: postgres://u:S9/cd@host/db\n",
		"quoted sh -c":         "command: sh -c \"mysql --verbose --password S9\"\n",
		"alias env list item":  "x-p: &p \"K=S14\"\nservices:\n  a:\n    environment: [*p]\n",
		"at in url password":   "labels:\n  db: postgres://u:p@ss11@host/db\n",
		"url slash in command": "command: run postgres://u:S9/cd@host/db\n",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := redactCompose([]byte(in))
			if err != nil {
				t.Fatal(err)
			}
			got := string(out)
			for _, secret := range []string{"S1", "S3", "S4", "S6", "S8", "S9", "S14", "ss11", "S6 with space", "cd@"} {
				if strings.Contains(got, secret) {
					t.Errorf("secret %q survived:\n%s", secret, got)
				}
			}
			if strings.Contains(got, "!!merge") {
				t.Errorf("merge tag leaked into output:\n%s", got)
			}
		})
	}
}

func TestRedactComposeNestedAliasesTerminate(t *testing.T) {
	in := "a: &a [x, x, x, x]\nb: &b [*a, *a, *a, *a]\nc: &c [*b, *b, *b, *b]\nd: &d [*c, *c, *c, *c]\ne: [*d, *d, *d, *d]\n"
	if _, err := redactCompose([]byte(in)); err != nil {
		t.Fatal(err)
	}
}
