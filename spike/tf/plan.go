package tf

import (
	"fmt"
	"os"
	"strings"
	"time"
)

// Inputs are operator-supplied. An empty field is missing. Nothing here
// is filled from a fixture chart, a fixture factory, or a driver constant.
type Inputs struct {
	Cluster     string
	Chart       string
	ImageTag    string
	DefA        string
	DefB        string
	API         string
	AdminKey    string
	KeyA        string
	KeyB        string
	GitHubAPI   string
	GitHubToken string
	RoleA       string
	RoleB       string
	DraftWait   string
	Values      string
}

// layout is the install command plus the two factories read from disk.
type layout struct {
	Template []string
	Install  []string
	A        Factory
	B        Factory
}

type check struct {
	name string
	pass bool
	why  string
}

// Plan validates every independent input. It does not install and it does
// not call helm. A failed plan lists every check that could run.
func Plan(in Inputs) (layout, error) {
	var rows []check
	cluster := strings.TrimSpace(in.Cluster)
	rows = append(rows, present("cluster", cluster))

	chart := strings.TrimSpace(in.Chart)
	switch {
	case chart == "":
		rows = append(rows, check{name: "chart", why: "missing"})
	case strings.Contains(chart, "ghcr.io/acme"):
		rows = append(rows, check{name: "chart", why: "ghcr.io/acme"})
	default:
		info, err := os.Stat(chart)
		if err != nil || !info.IsDir() {
			rows = append(rows, check{name: "chart", why: "missing"})
		} else {
			rows = append(rows, check{name: "chart", pass: true})
		}
	}

	values := strings.TrimSpace(in.Values)
	rows = append(rows, valuesCheck(values))

	tag := strings.TrimSpace(in.ImageTag)
	if tag == "" || strings.EqualFold(tag, "latest") {
		rows = append(rows, check{name: "image tag", why: "empty or latest"})
	} else {
		rows = append(rows, check{name: "image tag", pass: true})
	}

	a, aRow := loadCheck("definition A", in.DefA, in.RoleA)
	b, bRow := loadCheck("definition B", in.DefB, in.RoleB)
	rows = append(rows, aRow, bRow)
	if aRow.pass && bRow.pass {
		if a.Repo == b.Repo {
			rows = append(rows, check{name: "repos", why: "same repository"})
		} else {
			rows = append(rows, check{name: "repos", pass: true})
		}
	} else {
		rows = append(rows, check{name: "repos", why: "missing"})
	}

	rows = append(rows, present("api", strings.TrimSpace(in.API)))
	admin := strings.TrimSpace(in.AdminKey)
	rows = append(rows, present("admin key", admin))
	rows = append(rows, keyCheck("key A", in.KeyA, admin))
	rows = append(rows, keyCheck("key B", in.KeyB, admin))
	if strings.TrimSpace(in.KeyA) != "" && strings.TrimSpace(in.KeyA) == strings.TrimSpace(in.KeyB) {
		rows = append(rows, check{name: "keys", why: "not distinct"})
	} else if strings.TrimSpace(in.KeyA) != "" && strings.TrimSpace(in.KeyB) != "" {
		rows = append(rows, check{name: "keys", pass: true})
	} else {
		rows = append(rows, check{name: "keys", why: "missing"})
	}
	rows = append(rows, present("role A", strings.TrimSpace(in.RoleA)))
	rows = append(rows, present("role B", strings.TrimSpace(in.RoleB)))
	if _, err := waitDuration(in.DraftWait); err != nil {
		rows = append(rows, check{name: "draft wait", why: "missing"})
	} else {
		rows = append(rows, check{name: "draft wait", pass: true})
	}
	rows = append(rows, present("github api", strings.TrimSpace(in.GitHubAPI)))
	token := strings.TrimSpace(in.GitHubToken)
	switch {
	case token == "":
		rows = append(rows, check{name: "github token", why: "missing"})
	case admin != "" && token == admin:
		rows = append(rows, check{name: "github token", why: "actor is the admin key"})
	default:
		rows = append(rows, check{name: "github token", pass: true})
	}

	text := formatChecks(rows)
	for _, row := range rows {
		if !row.pass {
			return layout{}, fmt.Errorf("%s", text)
		}
	}
	return layout{
		Template: helmTemplate(chart, tag, values),
		Install:  helmInstall(chart, tag, cluster, values),
		A:        a,
		B:        b,
	}, nil
}

func valuesCheck(path string) check {
	if path == "" {
		return check{name: "values", why: "missing"}
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() == 0 {
		return check{name: "values", why: "missing"}
	}
	file, err := os.Open(path)
	if err != nil {
		return check{name: "values", why: "missing"}
	}
	_ = file.Close()
	return check{name: "values", pass: true}
}

func present(name, value string) check {
	if value == "" {
		return check{name: name, why: "missing"}
	}
	return check{name: name, pass: true}
}

func keyCheck(name, key, admin string) check {
	key = strings.TrimSpace(key)
	if key == "" {
		return check{name: name, why: "missing"}
	}
	if admin != "" && key == admin {
		return check{name: name, why: "actor is the admin key"}
	}
	return check{name: name, pass: true}
}

func loadCheck(name, dir, roleDir string) (Factory, check) {
	f, err := loadFactory(dir, roleDir)
	if err != nil {
		return Factory{}, check{name: name, why: err.Error()}
	}
	return f, check{name: name, pass: true}
}

func waitDuration(raw string) (time.Duration, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0, fmt.Errorf("missing")
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, fmt.Errorf("missing")
	}
	return d, nil
}

func formatChecks(rows []check) string {
	var b strings.Builder
	for _, row := range rows {
		if row.pass {
			fmt.Fprintf(&b, "%s PASS\n", row.name)
			continue
		}
		fmt.Fprintf(&b, "%s FAIL %s\n", row.name, row.why)
	}
	return b.String()
}

func helmTemplate(chart, tag, values string) []string {
	return []string{
		"helm", "template", "factory", chart,
		"--namespace", "factory",
		"-f", values,
		"--set", "global.image.tag=" + tag,
	}
}

func helmInstall(chart, tag, cluster, values string) []string {
	return []string{
		"helm", "upgrade", "--install", "factory", chart,
		"--namespace", "factory",
		"--create-namespace",
		"--kube-context", cluster,
		"--wait",
		"-f", values,
		"--set", "global.image.tag=" + tag,
	}
}

// InputsFromEnv reads the operator environment. Unset variables stay empty.
func InputsFromEnv(getenv func(string) string) Inputs {
	return Inputs{
		Cluster:     getenv("TF_CLUSTER"),
		Chart:       getenv("TF_CHART"),
		ImageTag:    getenv("TF_IMAGE_TAG"),
		DefA:        getenv("TF_DEFINITION_A"),
		DefB:        getenv("TF_DEFINITION_B"),
		API:         getenv("TF_API_BASE"),
		AdminKey:    getenv("FACTORY_API_KEY"),
		KeyA:        getenv("TF_KEY_A"),
		KeyB:        getenv("TF_KEY_B"),
		GitHubAPI:   getenv("TF_GITHUB_API"),
		GitHubToken: getenv("TF_GITHUB_TOKEN"),
		RoleA:       getenv("TF_ROLE_A"),
		RoleB:       getenv("TF_ROLE_B"),
		DraftWait:   getenv("TF_DRAFT_WAIT"),
		Values:      getenv("TF_VALUES"),
	}
}
