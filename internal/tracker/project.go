package tracker

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/pathx"
)

var ErrProjectBindingNeeded = errors.New("project data is not linked to this workspace; confirm the project binding first")

type projectObservation struct {
	root   string
	name   string
	key    string
	remote string
}

func observeProject(cwd string) projectObservation {
	root := pathx.Clean(cwd)
	if root == "" {
		root = cwd
	}
	if out, err := exec.Command("git", "-C", cwd, "rev-parse", "--show-toplevel").Output(); err == nil {
		if top := strings.TrimSpace(string(out)); top != "" {
			root = pathx.Clean(top)
		}
	}
	remote := ""
	if out, err := exec.Command("git", "-C", root, "remote", "get-url", "origin").Output(); err == nil {
		remote = normalizeRemote(strings.TrimSpace(string(out)))
	}
	base := filepath.Base(root)
	if base == "." || base == string(filepath.Separator) || base == "" {
		base = "project"
	}
	return projectObservation{root: root, name: base, key: projectKey(base), remote: remote}
}

func newProjectID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "prj_" + hex.EncodeToString(b[:])
}

func (s *Service) initProject(ctx context.Context, cwd string) error {
	obs := observeProject(cwd)
	s.observed = obs
	s.workspace = pathx.Clean(cwd)
	if err := s.backfillProjectHistory(ctx); err != nil {
		return err
	}
	return s.resolveProject(ctx, obs)
}

func (s *Service) resolveProject(ctx context.Context, obs projectObservation) error {
	pathKey := pathx.Key(obs.root)
	byPath, err := s.projectsForPath(ctx, pathKey)
	if err != nil {
		return err
	}
	if len(byPath) == 1 {
		return s.bindExisting(ctx, byPath[0], obs)
	}
	if obs.remote != "" {
		byOrigin, err := s.projectsForOrigin(ctx, obs.remote)
		if err != nil {
			return err
		}
		if len(byOrigin) == 1 {
			return s.bindExisting(ctx, byOrigin[0], obs)
		}
	}
	var total int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tracker_projects`).Scan(&total); err != nil {
		return err
	}
	if total == 0 {
		p, err := s.insertProject(ctx, obs)
		if err != nil {
			return err
		}
		return s.setLinked(p)
	}
	candidates, err := s.projectCandidates(ctx, obs)
	if err != nil {
		return err
	}
	placeholder := Project{Key: obs.key, Name: obs.name, Root: obs.root, Remote: obs.remote}
	s.setPending(placeholder, ProjectBinding{
		Status: BindingNeedsConfirmation, Path: s.workspace, ObservedRoot: obs.root,
		ObservedRemote: obs.remote,
		Message:        "This folder is not linked to any project in this database yet. Review the existing projects and confirm which history belongs to this folder, or create a new project.",
		Candidates:     candidates,
	})
	return nil
}

func (s *Service) projectsForPath(ctx context.Context, pathKey string) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id,p.key,p.name,p.root,p.created_at
		FROM tracker_projects p JOIN tracker_project_paths pp ON pp.project_id=p.id
		WHERE pp.path_key=? ORDER BY p.created_at ASC`, pathKey)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanProjects(rows)
}

func (s *Service) projectsForOrigin(ctx context.Context, remote string) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id,p.key,p.name,p.root,p.created_at
		FROM tracker_projects p JOIN tracker_project_origins po ON po.project_id=p.id
		WHERE po.remote=? ORDER BY p.created_at ASC`, remote)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanProjects(rows)
}

func scanProjects(rows *sql.Rows) ([]Project, error) {
	var out []Project
	for rows.Next() {
		var p Project
		var created string
		if err := rows.Scan(&p.ID, &p.Key, &p.Name, &p.Root, &created); err != nil {
			return nil, err
		}
		p.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) insertProject(ctx context.Context, obs projectObservation) (Project, error) {
	key := obs.key
	for i := 2; ; i++ {
		var one int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM tracker_projects WHERE key=?`, key).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return Project{}, err
		}
		key = fmt.Sprintf("%s%d", obs.key, i)
	}
	now := time.Now()
	p := Project{ID: newProjectID(), Key: key, Name: obs.name, Root: obs.root, Remote: obs.remote, CreatedAt: now}
	_, err := s.db.ExecContext(ctx, `INSERT INTO tracker_projects(id,key,name,root,created_at) VALUES(?,?,?,?,?)`,
		p.ID, p.Key, p.Name, p.Root, p.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return Project{}, err
	}
	if err := s.attachPathAndOrigin(ctx, p.ID, obs); err != nil {
		return Project{}, err
	}
	return p, nil
}

func (s *Service) bindExisting(ctx context.Context, p Project, obs projectObservation) error {
	if err := s.attachPathAndOrigin(ctx, p.ID, obs); err != nil {
		return err
	}
	if !pathx.Same(p.Root, obs.root) {
		if _, err := s.db.ExecContext(ctx, `UPDATE tracker_projects SET root=? WHERE id=?`, obs.root, p.ID); err != nil {
			return err
		}
		p.Root = obs.root
	}
	p.Remote = obs.remote
	return s.setLinked(p)
}

func (s *Service) attachPathAndOrigin(ctx context.Context, projectID string, obs projectObservation) error {
	now := time.Now().Format(time.RFC3339Nano)
	pathKey := pathx.Key(obs.root)
	if _, err := s.db.ExecContext(ctx, `DELETE FROM tracker_project_paths WHERE path_key=? AND project_id<>?`, pathKey, projectID); err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `INSERT INTO tracker_project_paths(project_id,path,path_key,first_seen_at,last_seen_at)
		VALUES(?,?,?,?,?)
		ON CONFLICT(path_key) DO UPDATE SET project_id=excluded.project_id,path=excluded.path,last_seen_at=excluded.last_seen_at`,
		projectID, obs.root, pathKey, now, now); err != nil {
		return err
	}
	if obs.remote == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO tracker_project_origins(project_id,remote,first_seen_at,last_seen_at)
		VALUES(?,?,?,?)
		ON CONFLICT(project_id,remote) DO UPDATE SET last_seen_at=excluded.last_seen_at`,
		projectID, obs.remote, now, now)
	return err
}

func (s *Service) backfillProjectHistory(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id,p.root,p.created_at FROM tracker_projects p
		ORDER BY (SELECT COUNT(*) FROM tracker_tasks t WHERE t.project_id=p.id) DESC, p.created_at ASC`)
	if err != nil {
		return err
	}
	type row struct{ id, root, created string }
	var projects []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.root, &r.created); err != nil {
			rows.Close()
			return err
		}
		projects = append(projects, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, p := range projects {
		if strings.TrimSpace(p.root) == "" {
			continue
		}
		seen := p.created
		if seen == "" {
			seen = time.Now().Format(time.RFC3339Nano)
		}
		_, _ = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO tracker_project_paths(project_id,path,path_key,first_seen_at,last_seen_at)
			VALUES(?,?,?,?,?)`, p.id, p.root, pathx.Key(p.root), seen, seen)
	}
	return nil
}

func (s *Service) projectCandidates(ctx context.Context, obs projectObservation) ([]ProjectCandidate, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT p.id,p.key,p.name,p.root,p.created_at,
		(SELECT COUNT(*) FROM tracker_tasks t WHERE t.project_id=p.id),
		COALESCE((SELECT MAX(updated_at) FROM tracker_tasks t WHERE t.project_id=p.id), p.created_at)
		FROM tracker_projects p ORDER BY p.created_at ASC`)
	if err != nil {
		return nil, err
	}
	var out []ProjectCandidate
	for rows.Next() {
		var c ProjectCandidate
		var created, lastUsed string
		if err := rows.Scan(&c.ID, &c.Key, &c.Name, &c.Root, &created, &c.TaskCount, &lastUsed); err != nil {
			rows.Close()
			return nil, err
		}
		c.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		c.LastUsedAt, _ = time.Parse(time.RFC3339Nano, lastUsed)
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for i := range out {
		out[i].Paths, _ = s.projectPaths(ctx, out[i].ID)
		out[i].Origins, _ = s.projectOrigins(ctx, out[i].ID)
		if out[i].Remote == "" && len(out[i].Origins) > 0 {
			out[i].Remote = out[i].Origins[0]
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		mi := strings.EqualFold(out[i].Name, obs.name) || strings.EqualFold(out[i].Key, obs.key)
		mj := strings.EqualFold(out[j].Name, obs.name) || strings.EqualFold(out[j].Key, obs.key)
		if mi != mj {
			return mi
		}
		if out[i].TaskCount != out[j].TaskCount {
			return out[i].TaskCount > out[j].TaskCount
		}
		return out[i].LastUsedAt.After(out[j].LastUsedAt)
	})
	if out == nil {
		out = []ProjectCandidate{}
	}
	return out, nil
}

func (s *Service) projectPaths(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path FROM tracker_project_paths WHERE project_id=? ORDER BY last_seen_at DESC,path ASC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *Service) projectOrigins(ctx context.Context, projectID string) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT remote FROM tracker_project_origins WHERE project_id=? ORDER BY last_seen_at DESC,remote ASC`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var remote string
		if err := rows.Scan(&remote); err != nil {
			return nil, err
		}
		out = append(out, remote)
	}
	return out, rows.Err()
}

func (s *Service) setLinked(p Project) error {
	s.projectMu.Lock()
	s.project = p
	s.binding = ProjectBinding{Status: BindingLinked, Path: s.workspace, ObservedRoot: p.Root, ObservedRemote: p.Remote}
	s.projectMu.Unlock()
	s.publishProjectLinked(p)
	return nil
}

func (s *Service) publishProjectLinked(p Project) {
	if s.bus != nil {
		s.bus.Publish(domain.Event{Time: time.Now(), Type: "project.linked", Text: "linked project " + p.Name})
	}
}

func (s *Service) setPending(p Project, binding ProjectBinding) {
	s.projectMu.Lock()
	s.project = p
	s.binding = binding
	s.projectMu.Unlock()
}

func (s *Service) currentProject() Project {
	s.projectMu.RLock()
	defer s.projectMu.RUnlock()
	return s.project
}

func (s *Service) projectID() string { return s.currentProject().ID }

// Project returns the linked local project. While a binding is pending it
// returns an observed placeholder with an empty ID and never reuses old data.
func (s *Service) Project() Project { return s.currentProject() }

// Binding reports whether this workspace is linked to a project and, when it
// is not, shows the existing projects that can be linked explicitly.
func (s *Service) Binding() ProjectBinding {
	s.projectMu.RLock()
	defer s.projectMu.RUnlock()
	b := s.binding
	b.Candidates = append([]ProjectCandidate(nil), b.Candidates...)
	for i := range b.Candidates {
		b.Candidates[i].Paths = append([]string(nil), b.Candidates[i].Paths...)
		b.Candidates[i].Origins = append([]string(nil), b.Candidates[i].Origins...)
	}
	return b
}

// BindProject explicitly links the current workspace path to an existing local
// project without changing its ID or rewriting task ownership.
func (s *Service) BindProject(ctx context.Context, projectID string) (Project, error) {
	projectID = strings.TrimSpace(projectID)
	if projectID == "" {
		return Project{}, fmt.Errorf("project id is required")
	}
	s.projectMu.Lock()
	if s.project.ID != "" && s.project.ID != projectID {
		existing := s.project.ID
		s.projectMu.Unlock()
		return Project{}, fmt.Errorf("workspace is already linked to project %s", existing)
	}
	var p Project
	var created string
	err := s.db.QueryRowContext(ctx, `SELECT id,key,name,root,created_at FROM tracker_projects WHERE id=?`, projectID).
		Scan(&p.ID, &p.Key, &p.Name, &p.Root, &created)
	if errors.Is(err, sql.ErrNoRows) {
		s.projectMu.Unlock()
		return Project{}, fmt.Errorf("project %s was not found", projectID)
	}
	if err != nil {
		s.projectMu.Unlock()
		return Project{}, err
	}
	p.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if err := s.attachPathAndOrigin(ctx, p.ID, s.observed); err != nil {
		s.projectMu.Unlock()
		return Project{}, err
	}
	if !pathx.Same(p.Root, s.observed.root) {
		if _, err := s.db.ExecContext(ctx, `UPDATE tracker_projects SET root=? WHERE id=?`, s.observed.root, p.ID); err != nil {
			s.projectMu.Unlock()
			return Project{}, err
		}
		p.Root = s.observed.root
	}
	p.Remote = s.observed.remote
	s.project = p
	s.binding = ProjectBinding{Status: BindingLinked, Path: s.workspace, ObservedRoot: p.Root, ObservedRemote: p.Remote}
	s.projectMu.Unlock()
	s.publishProjectLinked(p)
	return p, nil
}

// CreateProject creates a fresh local project for an unresolved workspace
// without touching any existing project rows or tasks.
func (s *Service) CreateProject(ctx context.Context) (Project, error) {
	s.projectMu.Lock()
	if s.project.ID != "" {
		existing := s.project.ID
		s.projectMu.Unlock()
		return Project{}, fmt.Errorf("workspace is already linked to project %s", existing)
	}
	p, err := s.insertProject(ctx, s.observed)
	if err != nil {
		s.projectMu.Unlock()
		return Project{}, err
	}
	s.project = p
	s.binding = ProjectBinding{Status: BindingLinked, Path: s.workspace, ObservedRoot: p.Root, ObservedRemote: p.Remote}
	s.projectMu.Unlock()
	s.publishProjectLinked(p)
	return p, nil
}

func (s *Service) requireBound() error {
	if s.projectID() == "" {
		return ErrProjectBindingNeeded
	}
	return nil
}
