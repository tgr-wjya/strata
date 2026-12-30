package store

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/tgr-wjya/strata/internal/parser"
	_ "modernc.org/sqlite"
)

const DBFileName = ".strata.db"

type Store struct {
	Root string
	DB   *sql.DB
}

type BuildStats struct {
	Docs        int           `json:"docs"`
	Sections    int           `json:"sections"`
	Edges       int           `json:"edges"`
	TotalTokens int           `json:"total_tokens"`
	Rebuilt     bool          `json:"rebuilt"`
	Duration    time.Duration `json:"duration_ms"`
}

type DocRecord struct {
	ID         string   `json:"id"`
	Path       string   `json:"path"`
	Title      string   `json:"title"`
	Status     string   `json:"status"`
	Type       string   `json:"type"`
	Domain     string   `json:"domain"`
	Summary    string   `json:"summary"`
	Aliases    []string `json:"aliases"`
	Owns       []string `json:"owns"`
	Supersedes []string `json:"supersedes"`
	Tokens     int      `json:"tokens"`
}

type EdgeRecord struct {
	SrcID    string `json:"src_id"`
	DstID    string `json:"dst_id"`
	Kind     string `json:"kind"`
	Resolved bool   `json:"resolved"`
}

type SectionHit struct {
	SectionID  int64   `json:"section_id"`
	DocID      string  `json:"doc_id"`
	Path       string  `json:"path"`
	Title      string  `json:"title"`
	Status     string  `json:"status"`
	Domain     string  `json:"domain"`
	Heading    string  `json:"heading"`
	Breadcrumb string  `json:"breadcrumb"`
	StartLine  int     `json:"start_line"`
	EndLine    int     `json:"end_line"`
	Tokens     int     `json:"tokens"`
	Body       string  `json:"body"`
	Snippet    string  `json:"snippet"`
	Rank       float64 `json:"rank"`
}

var skipDirs = map[string]bool{
	".git":         true,
	"node_modules": true,
	"vendor":       true,
	"dist":         true,
	"build":        true,
	"__pycache__":  true,
}

var ftsTokenRe = regexp.MustCompile(`[A-Za-z0-9À-ÿ_]+`)

// OpenOrBuild opens the local .strata.db for root, rebuilding automatically if stale or missing.
func OpenOrBuild(root string) (*Store, BuildStats, error) {
	return openInternal(root, false)
}

// Rebuild forces a full rebuild of .strata.db for root.
func Rebuild(root string) (*Store, BuildStats, error) {
	return openInternal(root, true)
}

func openInternal(root string, force bool) (*Store, BuildStats, error) {
	start := time.Now()
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, BuildStats{}, err
	}

	files, fp, err := scanMarkdownFiles(absRoot)
	if err != nil {
		return nil, BuildStats{}, err
	}

	dbPath := filepath.Join(absRoot, DBFileName)
	if !force {
		if _, statErr := os.Stat(dbPath); statErr == nil {
			db, err := sql.Open("sqlite", dbPath)
			if err == nil {
				var savedFP string
				if qErr := db.QueryRow("SELECT value FROM meta WHERE key = 'fingerprint'").Scan(&savedFP); qErr == nil && savedFP == fp {
					stats := loadStats(db)
					stats.Rebuilt = false
					stats.Duration = time.Since(start)
					return &Store{Root: absRoot, DB: db}, stats, nil
				}
				_ = db.Close()
			}
		}
	}

	// Build into temp file and atomically rename
	tmpPath := fmt.Sprintf("%s.tmp.%d", dbPath, time.Now().UnixNano())
	_ = os.Remove(tmpPath)
	db, err := sql.Open("sqlite", tmpPath)
	if err != nil {
		return nil, BuildStats{}, err
	}

	if err := initSchema(db); err != nil {
		_ = db.Close()
		_ = os.Remove(tmpPath)
		return nil, BuildStats{}, err
	}

	stats, err := populateDB(db, absRoot, files, fp)
	if err != nil {
		_ = db.Close()
		_ = os.Remove(tmpPath)
		return nil, BuildStats{}, err
	}
	if err := db.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return nil, BuildStats{}, err
	}
	_ = os.Remove(dbPath)
	if err := os.Rename(tmpPath, dbPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, BuildStats{}, err
	}

	finalDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, BuildStats{}, err
	}
	stats.Rebuilt = true
	stats.Duration = time.Since(start)
	return &Store{Root: absRoot, DB: finalDB}, stats, nil
}

func (s *Store) Close() error {
	if s == nil || s.DB == nil {
		return nil
	}
	return s.DB.Close()
}

func scanMarkdownFiles(absRoot string) ([]string, string, error) {
	var rels []string
	err := filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != absRoot {
				name := d.Name()
				if skipDirs[name] || strings.HasPrefix(name, ".") {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return nil
		}
		rel, err := filepath.Rel(absRoot, p)
		if err != nil {
			return err
		}
		rels = append(rels, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	sort.Strings(rels)

	h := sha256.New()
	for _, rel := range rels {
		st, err := os.Stat(filepath.Join(absRoot, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		_, _ = fmt.Fprintf(h, "%s:%d:%d\n", rel, st.Size(), st.ModTime().UnixNano())
	}
	return rels, hex.EncodeToString(h.Sum(nil)), nil
}

func initSchema(db *sql.DB) error {
	_, err := db.Exec(`
		PRAGMA synchronous = OFF;
		PRAGMA journal_mode = OFF;
		PRAGMA temp_store = MEMORY;

		CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
		CREATE TABLE docs (
			id TEXT PRIMARY KEY,
			path TEXT NOT NULL UNIQUE,
			title TEXT NOT NULL,
			status TEXT NOT NULL,
			type TEXT NOT NULL,
			domain TEXT NOT NULL,
			summary TEXT NOT NULL,
			aliases_json TEXT NOT NULL,
			owns_json TEXT NOT NULL,
			supersedes_json TEXT NOT NULL,
			tokens INTEGER NOT NULL
		);
		CREATE TABLE edges (
			src_id TEXT NOT NULL,
			dst_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			resolved INTEGER NOT NULL
		);
		CREATE INDEX idx_edges_src ON edges(src_id);
		CREATE INDEX idx_edges_dst ON edges(dst_id);

		CREATE TABLE sections (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			doc_id TEXT NOT NULL,
			path TEXT NOT NULL,
			heading TEXT NOT NULL,
			breadcrumb TEXT NOT NULL,
			level INTEGER NOT NULL,
			start_line INTEGER NOT NULL,
			end_line INTEGER NOT NULL,
			tokens INTEGER NOT NULL,
			body TEXT NOT NULL
		);
		CREATE INDEX idx_sections_doc ON sections(doc_id);

		CREATE VIRTUAL TABLE sections_fts USING fts5(
			section_id UNINDEXED,
			doc_id,
			title,
			aliases,
			heading,
			body,
			tokenize='porter unicode61'
		);
	`)
	return err
}

func populateDB(db *sql.DB, absRoot string, rels []string, fp string) (BuildStats, error) {
	docs := make([]parser.Document, 0, len(rels))
	idByLower := make(map[string]string, len(rels))
	idByPath := make(map[string]string, len(rels))
	idByStem := make(map[string]string, len(rels))
	usedIDs := make(map[string]int, len(rels))

	for _, rel := range rels {
		raw, err := os.ReadFile(filepath.Join(absRoot, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		doc := parser.ParseDocument(rel, string(raw))
		// Guarantee unique primary ID even in messy public repos
		if count, exists := usedIDs[strings.ToLower(doc.ID)]; exists {
			usedIDs[strings.ToLower(doc.ID)] = count + 1
			doc.ID = strings.TrimSuffix(rel, filepath.Ext(rel))
		} else {
			usedIDs[strings.ToLower(doc.ID)] = 1
		}
		docs = append(docs, doc)
		idByLower[strings.ToLower(doc.ID)] = doc.ID
		idByPath[strings.ToLower(doc.Path)] = doc.ID
		stem := strings.ToLower(strings.TrimSuffix(filepath.Base(doc.Path), filepath.Ext(doc.Path)))
		if _, exists := idByStem[stem]; !exists {
			idByStem[stem] = doc.ID
		}
	}

	tx, err := db.Begin()
	if err != nil {
		return BuildStats{}, err
	}
	defer func() { _ = tx.Rollback() }()

	docStmt, err := tx.Prepare(`INSERT INTO docs (id, path, title, status, type, domain, summary, aliases_json, owns_json, supersedes_json, tokens) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return BuildStats{}, err
	}
	defer docStmt.Close()

	secStmt, err := tx.Prepare(`INSERT INTO sections (doc_id, path, heading, breadcrumb, level, start_line, end_line, tokens, body) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return BuildStats{}, err
	}
	defer secStmt.Close()

	ftsStmt, err := tx.Prepare(`INSERT INTO sections_fts (section_id, doc_id, title, aliases, heading, body) VALUES (?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return BuildStats{}, err
	}
	defer ftsStmt.Close()

	edgeStmt, err := tx.Prepare(`INSERT INTO edges (src_id, dst_id, kind, resolved) VALUES (?, ?, ?, ?)`)
	if err != nil {
		return BuildStats{}, err
	}
	defer edgeStmt.Close()

	var stats BuildStats
	stats.Docs = len(docs)

	for _, d := range docs {
		stats.TotalTokens += d.Tokens
		aliasesJSON, _ := json.Marshal(nonNilSlice(d.Aliases))
		ownsJSON, _ := json.Marshal(nonNilSlice(d.Owns))
		supJSON, _ := json.Marshal(nonNilSlice(d.Supersedes))

		if _, err := docStmt.Exec(d.ID, d.Path, d.Title, d.Status, d.Type, d.Domain, d.Summary, string(aliasesJSON), string(ownsJSON), string(supJSON), d.Tokens); err != nil {
			return BuildStats{}, err
		}

		aliasText := strings.Join(d.Aliases, " ")
		for _, s := range d.Sections {
			res, err := secStmt.Exec(d.ID, d.Path, s.Heading, s.Breadcrumb, s.Level, s.StartLine, s.EndLine, s.Tokens, s.Body)
			if err != nil {
				return BuildStats{}, err
			}
			sid, _ := res.LastInsertId()
			if _, err := ftsStmt.Exec(sid, d.ID, d.Title, aliasText, s.Breadcrumb, s.Body); err != nil {
				return BuildStats{}, err
			}
			stats.Sections++
		}

		edgeDedupe := make(map[string]struct{}, len(d.Edges))
		for _, e := range d.Edges {
			dst := e.Target
			resolved := 0
			low := strings.ToLower(dst)
			if canonical, ok := idByLower[low]; ok {
				dst = canonical
				resolved = 1
			} else if canonical, ok := idByPath[low]; ok {
				dst = canonical
				resolved = 1
			} else if canonical, ok := idByStem[strings.TrimSuffix(low, ".md")]; ok {
				dst = canonical
				resolved = 1
			}
			if dst == d.ID {
				continue
			}
			dedupeKey := dst + "\x00" + e.Kind
			if _, seen := edgeDedupe[dedupeKey]; seen {
				continue
			}
			edgeDedupe[dedupeKey] = struct{}{}
			if _, err := edgeStmt.Exec(d.ID, dst, e.Kind, resolved); err != nil {
				return BuildStats{}, err
			}
			stats.Edges++
		}
	}

	if _, err := tx.Exec("INSERT INTO meta (key, value) VALUES ('fingerprint', ?)", fp); err != nil {
		return BuildStats{}, err
	}
	if err := tx.Commit(); err != nil {
		return BuildStats{}, err
	}
	return stats, nil
}

func loadStats(db *sql.DB) BuildStats {
	var st BuildStats
	_ = db.QueryRow("SELECT COUNT(*), COALESCE(SUM(tokens), 0) FROM docs").Scan(&st.Docs, &st.TotalTokens)
	_ = db.QueryRow("SELECT COUNT(*) FROM sections").Scan(&st.Sections)
	_ = db.QueryRow("SELECT COUNT(*) FROM edges").Scan(&st.Edges)
	return st
}

func (s *Store) AllDocs() ([]DocRecord, error) {
	rows, err := s.DB.Query("SELECT id, path, title, status, type, domain, summary, aliases_json, owns_json, supersedes_json, tokens FROM docs ORDER BY domain, id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []DocRecord
	for rows.Next() {
		d, err := scanDoc(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) DocByID(id string) (*DocRecord, error) {
	row := s.DB.QueryRow("SELECT id, path, title, status, type, domain, summary, aliases_json, owns_json, supersedes_json, tokens FROM docs WHERE lower(id) = lower(?)", id)
	d, err := scanDocRow(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *Store) ResolveDoc(query string) (*DocRecord, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	docs, err := s.AllDocs()
	if err != nil {
		return nil, err
	}
	qLow := strings.ToLower(q)

	// Pass 1: exact ID, path, slug, title, or alias
	for i := range docs {
		d := &docs[i]
		if strings.ToLower(d.ID) == qLow || strings.ToLower(d.Path) == qLow || strings.ToLower(d.Title) == qLow {
			return d, nil
		}
		if parts := strings.Split(d.ID, "."); len(parts) > 1 && strings.ToLower(parts[len(parts)-1]) == qLow {
			return d, nil
		}
		for _, a := range d.Aliases {
			if strings.ToLower(a) == qLow {
				return d, nil
			}
		}
	}

	// Pass 2: unique substring match
	var matches []*DocRecord
	for i := range docs {
		d := &docs[i]
		if strings.Contains(strings.ToLower(d.ID), qLow) || strings.Contains(strings.ToLower(d.Title), qLow) {
			matches = append(matches, d)
			continue
		}
		for _, a := range d.Aliases {
			if strings.Contains(strings.ToLower(a), qLow) {
				matches = append(matches, d)
				break
			}
		}
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	return nil, nil
}

func (s *Store) AllEdges() ([]EdgeRecord, error) {
	rows, err := s.DB.Query("SELECT src_id, dst_id, kind, resolved FROM edges")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EdgeRecord
	for rows.Next() {
		var e EdgeRecord
		var res int
		if err := rows.Scan(&e.SrcID, &e.DstID, &e.Kind, &res); err != nil {
			return nil, err
		}
		e.Resolved = res == 1
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) EdgesFor(docID string) ([]EdgeRecord, error) {
	rows, err := s.DB.Query("SELECT src_id, dst_id, kind, resolved FROM edges WHERE src_id = ? OR dst_id = ?", docID, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []EdgeRecord
	for rows.Next() {
		var e EdgeRecord
		var res int
		if err := rows.Scan(&e.SrcID, &e.DstID, &e.Kind, &res); err != nil {
			return nil, err
		}
		e.Resolved = res == 1
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) SectionsByDoc(docID string) ([]SectionHit, error) {
	rows, err := s.DB.Query(`
		SELECT s.id, s.doc_id, s.path, d.title, d.status, d.domain, s.heading, s.breadcrumb, s.start_line, s.end_line, s.tokens, s.body
		FROM sections s
		JOIN docs d ON d.id = s.doc_id
		WHERE s.doc_id = ?
		ORDER BY s.start_line
	`, docID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SectionHit
	for rows.Next() {
		var h SectionHit
		if err := rows.Scan(&h.SectionID, &h.DocID, &h.Path, &h.Title, &h.Status, &h.Domain, &h.Heading, &h.Breadcrumb, &h.StartLine, &h.EndLine, &h.Tokens, &h.Body); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

func (s *Store) SearchSections(query string, limit int) ([]SectionHit, error) {
	if limit <= 0 {
		limit = 20
	}
	tokens := ftsTokenRe.FindAllString(query, -1)
	if len(tokens) == 0 {
		return nil, nil
	}
	quoted := make([]string, len(tokens))
	for i, tok := range tokens {
		quoted[i] = `"` + tok + `"`
	}

	andQ := strings.Join(quoted, " ")
	hits, err := s.runFTSSearch(andQ, limit)
	if err != nil {
		return nil, err
	}
	if len(hits) == 0 && len(quoted) > 1 {
		orQ := strings.Join(quoted, " OR ")
		hits, err = s.runFTSSearch(orQ, limit)
		if err != nil {
			return nil, err
		}
	}
	return hits, nil
}

func (s *Store) runFTSSearch(ftsQuery string, limit int) ([]SectionHit, error) {
	rows, err := s.DB.Query(`
		SELECT
			s.id,
			s.doc_id,
			s.path,
			d.title,
			d.status,
			d.domain,
			s.heading,
			s.breadcrumb,
			s.start_line,
			s.end_line,
			s.tokens,
			s.body,
			snippet(sections_fts, 5, '[', ']', '...', 24) AS snip,
			bm25(sections_fts, 0.0, 2.0, 5.0, 4.0, 3.0, 1.0) AS rank
		FROM sections_fts
		JOIN sections s ON s.id = sections_fts.section_id
		JOIN docs d ON d.id = s.doc_id
		WHERE sections_fts MATCH ?
		ORDER BY rank
		LIMIT ?
	`, ftsQuery, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []SectionHit
	for rows.Next() {
		var h SectionHit
		if err := rows.Scan(&h.SectionID, &h.DocID, &h.Path, &h.Title, &h.Status, &h.Domain, &h.Heading, &h.Breadcrumb, &h.StartLine, &h.EndLine, &h.Tokens, &h.Body, &h.Snippet, &h.Rank); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanDoc(r scanner) (DocRecord, error) {
	var d DocRecord
	var aJSON, oJSON, sJSON string
	if err := r.Scan(&d.ID, &d.Path, &d.Title, &d.Status, &d.Type, &d.Domain, &d.Summary, &aJSON, &oJSON, &sJSON, &d.Tokens); err != nil {
		return d, err
	}
	_ = json.Unmarshal([]byte(aJSON), &d.Aliases)
	_ = json.Unmarshal([]byte(oJSON), &d.Owns)
	_ = json.Unmarshal([]byte(sJSON), &d.Supersedes)
	return d, nil
}

func scanDocRow(r *sql.Row) (DocRecord, error) {
	return scanDoc(r)
}

func nonNilSlice(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
