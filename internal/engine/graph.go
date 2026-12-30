package engine

import (
	"fmt"
	"sort"
	"strings"

	"github.com/tgr-wjya/strata/internal/store"
)

type GraphNeighbor struct {
	Hop       int    `json:"hop"`
	Via       string `json:"via"`
	Direction string `json:"direction"`
	Kind      string `json:"kind"`
	DocID     string `json:"doc_id"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Path      string `json:"path,omitempty"`
	Resolved  bool   `json:"resolved"`
}

type AffectedResult struct {
	Target    store.DocRecord `json:"target"`
	Depth     int             `json:"depth"`
	Neighbors []GraphNeighbor `json:"neighbors"`
}

type PathStep struct {
	From string `json:"from"`
	Edge string `json:"edge"`
	To   string `json:"to"`
}

type PathResult struct {
	Source string     `json:"source"`
	Target string     `json:"target"`
	Found  bool       `json:"found"`
	Steps  []PathStep `json:"steps"`
}

type DomainSummary struct {
	Domain string            `json:"domain"`
	Count  int               `json:"count"`
	Docs   []store.DocRecord `json:"docs"`
}

type AtlasResult struct {
	TotalDocs    int             `json:"total_docs"`
	TotalTokens  int             `json:"total_tokens"`
	StatusCounts map[string]int  `json:"status_counts"`
	Domains      []DomainSummary `json:"domains"`
}

func buildAdjacency(st *store.Store) (map[string][]store.EdgeRecord, map[string][]store.EdgeRecord, error) {
	edges, err := st.AllEdges()
	if err != nil {
		return nil, nil, err
	}
	out := make(map[string][]store.EdgeRecord)
	in := make(map[string][]store.EdgeRecord)
	for _, e := range edges {
		out[e.SrcID] = append(out[e.SrcID], e)
		in[e.DstID] = append(in[e.DstID], e)
	}
	return out, in, nil
}

// Affected performs bidirectional BFS up to depth hops from target.
func Affected(st *store.Store, targetQuery string, depth int) (*AffectedResult, error) {
	if depth <= 0 {
		depth = 2
	}
	target, err := st.ResolveDoc(targetQuery)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, fmt.Errorf("document not found: %q", targetQuery)
	}

	allDocs, err := st.AllDocs()
	if err != nil {
		return nil, err
	}
	docMap := make(map[string]store.DocRecord, len(allDocs))
	for _, d := range allDocs {
		docMap[d.ID] = d
	}

	outAdj, inAdj, err := buildAdjacency(st)
	if err != nil {
		return nil, err
	}

	type qItem struct {
		id  string
		hop int
	}
	visited := map[string]int{target.ID: 0}
	queue := []qItem{{id: target.ID, hop: 0}}
	var neighbors []GraphNeighbor

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur.hop >= depth {
			continue
		}

		type linkInfo struct {
			id   string
			dir  string
			kind string
		}
		adjMap := make(map[string]linkInfo)
		for _, e := range outAdj[cur.id] {
			adjMap[e.DstID] = linkInfo{id: e.DstID, dir: "->", kind: e.Kind}
		}
		for _, e := range inAdj[cur.id] {
			if prev, ok := adjMap[e.SrcID]; ok {
				prev.dir = "<->"
				adjMap[e.SrcID] = prev
			} else {
				adjMap[e.SrcID] = linkInfo{id: e.SrcID, dir: "<-", kind: e.Kind}
			}
		}

		keys := make([]string, 0, len(adjMap))
		for k := range adjMap {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		for _, nxt := range keys {
			if _, seen := visited[nxt]; seen {
				continue
			}
			visited[nxt] = cur.hop + 1
			li := adjMap[nxt]
			d, resolved := docMap[nxt]
			neighbors = append(neighbors, GraphNeighbor{
				Hop:       cur.hop + 1,
				Via:       cur.id,
				Direction: li.dir,
				Kind:      li.kind,
				DocID:     nxt,
				Title:     d.Title,
				Status:    d.Status,
				Path:      d.Path,
				Resolved:  resolved,
			})
			if resolved {
				queue = append(queue, qItem{id: nxt, hop: cur.hop + 1})
			}
		}
	}

	return &AffectedResult{
		Target:    *target,
		Depth:     depth,
		Neighbors: neighbors,
	}, nil
}

// ShortestPath finds the shortest undirected graph path between two docs.
func ShortestPath(st *store.Store, srcQuery, dstQuery string) (*PathResult, error) {
	src, err := st.ResolveDoc(srcQuery)
	if err != nil {
		return nil, err
	}
	if src == nil {
		return nil, fmt.Errorf("source not found: %q", srcQuery)
	}
	dst, err := st.ResolveDoc(dstQuery)
	if err != nil {
		return nil, err
	}
	if dst == nil {
		return nil, fmt.Errorf("target not found: %q", dstQuery)
	}

	if src.ID == dst.ID {
		return &PathResult{Source: src.ID, Target: dst.ID, Found: true}, nil
	}

	outAdj, inAdj, err := buildAdjacency(st)
	if err != nil {
		return nil, err
	}
	hasOut := func(a, b string) bool {
		for _, e := range outAdj[a] {
			if e.DstID == b {
				return true
			}
		}
		return false
	}

	parent := map[string]string{src.ID: ""}
	queue := []string{src.ID}
	found := false

	for len(queue) > 0 && !found {
		cur := queue[0]
		queue = queue[1:]
		nextSet := make(map[string]struct{})
		for _, e := range outAdj[cur] {
			nextSet[e.DstID] = struct{}{}
		}
		for _, e := range inAdj[cur] {
			nextSet[e.SrcID] = struct{}{}
		}
		nexts := make([]string, 0, len(nextSet))
		for k := range nextSet {
			nexts = append(nexts, k)
		}
		sort.Strings(nexts)

		for _, nxt := range nexts {
			if _, ok := parent[nxt]; ok {
				continue
			}
			parent[nxt] = cur
			if nxt == dst.ID {
				found = true
				break
			}
			queue = append(queue, nxt)
		}
	}

	if !found {
		return &PathResult{Source: src.ID, Target: dst.ID, Found: false}, nil
	}

	var chain []string
	for cur := dst.ID; cur != ""; cur = parent[cur] {
		chain = append(chain, cur)
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}

	steps := make([]PathStep, 0, len(chain)-1)
	for i := 0; i < len(chain)-1; i++ {
		a, b := chain[i], chain[i+1]
		arrow := "<-"
		if hasOut(a, b) && hasOut(b, a) {
			arrow = "<->"
		} else if hasOut(a, b) {
			arrow = "->"
		}
		steps = append(steps, PathStep{From: a, Edge: arrow, To: b})
	}
	return &PathResult{Source: src.ID, Target: dst.ID, Found: true, Steps: steps}, nil
}

// Atlas generates a compact domain-grouped overview of the corpus.
func Atlas(st *store.Store, maxPerDomain int) (*AtlasResult, error) {
	if maxPerDomain <= 0 {
		maxPerDomain = 15
	}
	docs, err := st.AllDocs()
	if err != nil {
		return nil, err
	}

	statusCounts := make(map[string]int)
	byDomain := make(map[string][]store.DocRecord)
	totalTokens := 0
	for _, d := range docs {
		totalTokens += d.Tokens
		stLabel := d.Status
		if stLabel == "" {
			stLabel = "(unclassified)"
		}
		statusCounts[stLabel]++
		dom := d.Domain
		if dom == "" {
			dom = "root"
		}
		byDomain[dom] = append(byDomain[dom], d)
	}

	domNames := make([]string, 0, len(byDomain))
	for k := range byDomain {
		domNames = append(domNames, k)
	}
	sort.Strings(domNames)

	domains := make([]DomainSummary, 0, len(domNames))
	for _, name := range domNames {
		list := byDomain[name]
		// Sort highest authority first so compact atlas shows authoritative docs at the top
		sort.SliceStable(list, func(i, j int) bool {
			ti := ClassifyStatus(list[i].Status, false).Tier
			tj := ClassifyStatus(list[j].Status, false).Tier
			if ti != tj {
				return ti > tj
			}
			return strings.ToLower(list[i].ID) < strings.ToLower(list[j].ID)
		})
		total := len(list)
		if len(list) > maxPerDomain {
			list = list[:maxPerDomain]
		}
		domains = append(domains, DomainSummary{
			Domain: name,
			Count:  total,
			Docs:   list,
		})
	}

	return &AtlasResult{
		TotalDocs:    len(docs),
		TotalTokens:  totalTokens,
		StatusCounts: statusCounts,
		Domains:      domains,
	}, nil
}
