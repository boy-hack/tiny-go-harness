package dag

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// HTMLRenderer writes a live, self-contained DAG visualization. It implements
// Handler and is registered via Runner.AddHandler or Config.GenerateHTML: it
// rewrites the output file whenever the graph changes or a phase advances.
type HTMLRenderer struct {
	store *Store
	path  string
	mu    sync.Mutex
}

// NewHTMLRenderer creates a renderer for store writing to path.
func NewHTMLRenderer(store *Store, path string) *HTMLRenderer {
	return &HTMLRenderer{store: store, path: path}
}

// HandleEvent implements Handler.
func (r *HTMLRenderer) HandleEvent(ev Event) {
	var run RunState
	switch e := ev.(type) {
	case Seeded:
		run = e.Run
	case GraphUpdated:
		run = e.Run
	case PhaseStarted:
		run = e.Run
	case PhaseEnded:
		run = e.Run
	case RunEnd:
		run = e.Run
	default:
		return
	}
	if err := r.render(run); err != nil {
		run.Summary += " [html render error: " + err.Error() + "]"
		_ = r.render(run)
	}
}

func (r *HTMLRenderer) render(run RunState) error {
	nodes, edges := r.store.Snapshot()
	payload := struct {
		Run   RunState `json:"run"`
		Nodes []Node   `json:"nodes"`
		Edges []Edge   `json:"edges"`
	}{Run: run, Nodes: nodes, Edges: edges}
	data, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("marshal graph: %w", err)
	}
	document := strings.Replace(pageTemplate, "__GRAPH_JSON__", string(data), 1)

	r.mu.Lock()
	defer r.mu.Unlock()
	if dir := filepath.Dir(r.path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("mkdir: %w", err)
		}
	}
	if err := os.WriteFile(r.path, []byte(document), 0o644); err != nil {
		return fmt.Errorf("write: %w", err)
	}
	return nil
}

// pageTemplate is a self-contained page. The JSON payload is embedded in a
// script tag: encoding/json HTML-escapes angle brackets, so it is safe.
const pageTemplate = `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>DAG Run</title>
<style>
  :root { color-scheme: light; }
  * { box-sizing: border-box; }
  body { margin: 0; font: 13px/1.45 -apple-system, "Segoe UI", sans-serif; background: #f6f7f9; color: #1f2328; }
  header { padding: 12px 16px; background: #fff; border-bottom: 1px solid #e3e6ea; display: flex; flex-wrap: wrap; gap: 8px 18px; align-items: center; }
  header .goal { font-weight: 600; }
  .pill { display: inline-block; padding: 2px 9px; border-radius: 999px; font-size: 12px; border: 1px solid #d5dae0; background: #f0f2f5; }
  .pill.ok { background: #e6f4ea; border-color: #c3e6cb; color: #137333; }
  .pill.bad { background: #fdecea; border-color: #f5c6c0; color: #b31412; }
  #legend { padding: 8px 16px; background: #fff; border-bottom: 1px solid #e3e6ea; display: flex; flex-wrap: wrap; gap: 6px 14px; align-items: center; }
  #legend .sw { display: inline-block; width: 11px; height: 11px; border-radius: 3px; margin-right: 4px; vertical-align: -1px; }
  main { display: flex; }
  #wrap { flex: 1; overflow: auto; padding: 10px; }
  aside { width: 340px; background: #fff; border-left: 1px solid #e3e6ea; padding: 14px; min-height: calc(100vh - 90px); }
  aside h2 { font-size: 14px; margin: 0 0 8px; }
  aside .row { margin: 4px 0; }
  aside .label { color: #57606a; font-size: 11px; text-transform: uppercase; letter-spacing: .4px; }
  aside pre { white-space: pre-wrap; word-break: break-word; margin: 4px 0; font: 12px/1.5 ui-monospace, Menlo, Consolas, monospace; }
  svg text { user-select: none; }
  .node rect { stroke-width: 1.5; cursor: pointer; }
  .node:hover rect { stroke-width: 3; }
  .edge { fill: none; }
  .edge.proves { stroke: #d93025; stroke-width: 2.5; }
  .edge.yields { stroke: #7b61ff; stroke-width: 1.5; stroke-dasharray: 5 4; }
  .edge.spawns { stroke: #57606a; stroke-width: 1.5; }
  .edge.derived_from { stroke: #b3bac1; stroke-width: 1; stroke-dasharray: 2 4; }
</style>
</head>
<body>
<header>
  <span class="goal" id="h-goal"></span>
  <span class="pill" id="h-phase"></span>
  <span class="pill" id="h-round"></span>
  <span class="pill" id="h-end"></span>
  <span class="pill" id="h-counts"></span>
  <span class="pill" id="h-updated"></span>
</header>
<div id="legend"></div>
<main>
  <div id="wrap"><svg id="graph"></svg></div>
  <aside>
    <h2>Node detail</h2>
    <div class="row"><div class="label">id · kind · state</div><div id="d-head"></div></div>
    <div class="row"><div class="label">origin · priority</div><div id="d-meta"></div></div>
    <div class="row"><div class="label">created / completed</div><div id="d-times"></div></div>
    <div class="row"><div class="label">summary</div><pre id="d-summary"></pre></div>
    <div class="row"><div class="label">detail</div><pre id="d-detail"></pre></div>
    <div class="row"><div class="label">extra</div><pre id="d-extra"></pre></div>
  </aside>
</main>
<script type="application/json" id="graph-data">__GRAPH_JSON__</script>
<script>
(function () {
  var data = JSON.parse(document.getElementById('graph-data').textContent);
  var nodes = data.nodes || [];
  var edges = data.edges || [];
  var run = data.run || {};
  var byId = {};
  nodes.forEach(function (n) { byId[n.local_id] = n; });

  var kindFill = {
    begin: '#9aa0a6', goal: '#80868b', bootstrap: '#4285f4', subgoal: '#12b5cb',
    intent: '#a78bfa', fact: '#fbbc04', finding: '#f97316', end: '#ea4335', hint: '#94a3b8'
  };
  var darkText = { fact: true, finding: true };
  var stateStroke = {
    open: '#6b7280', running: '#2563eb', done: '#16a34a', blocked: '#dc2626',
    error: '#dc2626', skipped: '#9ca3af', abandoned: '#9ca3af', invalidated: '#dc2626'
  };

  document.getElementById('h-goal').textContent = run.goal || '(no goal)';
  document.getElementById('h-phase').textContent = 'phase: ' + (run.phase || '-') + (run.beat ? '/' + run.beat : '');
  document.getElementById('h-round').textContent = 'round: ' + (run.round || 0);
  var endEl = document.getElementById('h-end');
  endEl.textContent = run.end_done ? 'end: proved' : 'end: open';
  endEl.className = 'pill ' + (run.end_done ? 'ok' : 'bad');
  var counts = { fact: 0, finding: 0, subgoal: 0, intent: 0, bootstrap: 0, end: 0, begin: 0 };
  nodes.forEach(function (n) { if (counts[n.kind] !== undefined) counts[n.kind]++; });
  document.getElementById('h-counts').textContent =
    'nodes ' + nodes.length + ' · facts ' + counts.fact + ' · findings ' + counts.finding +
    ' · subgoals ' + counts.subgoal + ' · edges ' + edges.length;
  var updated = run.updated_at || '';
  document.getElementById('h-updated').textContent = updated ? 'updated ' + updated.replace('T', ' ').slice(0, 19) : '';

  var legend = document.getElementById('legend');
  Object.keys(kindFill).forEach(function (k) {
    var s = document.createElement('span');
    var sw = document.createElement('span');
    sw.className = 'sw';
    sw.style.background = kindFill[k];
    s.appendChild(sw);
    s.appendChild(document.createTextNode(k));
    legend.appendChild(s);
  });

  var adj = {}, indeg = {}, depth = {};
  nodes.forEach(function (n) { adj[n.local_id] = []; indeg[n.local_id] = 0; });
  edges.forEach(function (e) {
    if (byId[e.src] && byId[e.dst]) { adj[e.src].push(e.dst); indeg[e.dst]++; }
  });
  var queue = [];
  nodes.forEach(function (n) { if (indeg[n.local_id] === 0) { depth[n.local_id] = 0; queue.push(n.local_id); } });
  var indegWork = {};
  Object.keys(indeg).forEach(function (k) { indegWork[k] = indeg[k]; });
  while (queue.length) {
    var u = queue.shift();
    adj[u].forEach(function (v) {
      var d = depth[u] + 1;
      if (depth[v] === undefined || depth[v] < d) depth[v] = d;
      indegWork[v]--;
      if (indegWork[v] === 0) queue.push(v);
    });
  }
  nodes.forEach(function (n) { if (depth[n.local_id] === undefined) depth[n.local_id] = 0; });
  var layers = {};
  nodes.forEach(function (n) {
    var d = depth[n.local_id];
    if (!layers[d]) layers[d] = [];
    layers[d].push(n);
  });

  var nodeW = 200, nodeH = 58, colGap = 240, rowGap = 76, pad = 30;
  var layerIds = Object.keys(layers).map(Number).sort(function (a, b) { return a - b; });
  var maxLayerSize = 1;
  layerIds.forEach(function (d) { maxLayerSize = Math.max(maxLayerSize, layers[d].length); });
  var width = layerIds.length * colGap + pad * 2;
  var height = maxLayerSize * rowGap + pad * 2;
  var pos = {};
  layerIds.forEach(function (d) {
    var list = layers[d];
    list.forEach(function (n, i) {
      var x = pad + d * colGap;
      var y = pad + i * rowGap + (maxLayerSize - list.length) * rowGap / 2;
      pos[n.local_id] = { x: x, y: y };
    });
  });

  var svg = document.getElementById('graph');
  svg.setAttribute('viewBox', '0 0 ' + width + ' ' + height);
  svg.setAttribute('width', width);
  svg.setAttribute('height', height);

  var defs = document.createElementNS('http://www.w3.org/2000/svg', 'defs');
  function marker(id, color) {
    var m = document.createElementNS('http://www.w3.org/2000/svg', 'marker');
    m.setAttribute('id', id);
    m.setAttribute('markerWidth', 10);
    m.setAttribute('markerHeight', 10);
    m.setAttribute('refX', 9);
    m.setAttribute('refY', 3);
    m.setAttribute('orient', 'auto');
    var p = document.createElementNS('http://www.w3.org/2000/svg', 'path');
    p.setAttribute('d', 'M0,0 L0,6 L9,3 z');
    p.setAttribute('fill', color);
    m.appendChild(p);
    defs.appendChild(m);
  }
  marker('arrow', '#57606a');
  marker('arrow-proves', '#d93025');
  svg.appendChild(defs);

  function center(id) {
    var p = pos[id];
    return { x: p.x + nodeW / 2, y: p.y + nodeH / 2 };
  }
  edges.forEach(function (e) {
    if (!pos[e.src] || !pos[e.dst]) return;
    var a = center(e.src), b = center(e.dst);
    var line = document.createElementNS('http://www.w3.org/2000/svg', 'line');
    line.setAttribute('x1', a.x);
    line.setAttribute('y1', a.y);
    line.setAttribute('x2', b.x);
    line.setAttribute('y2', b.y);
    line.setAttribute('class', 'edge ' + e.rel);
    line.setAttribute('marker-end', 'url(#' + (e.rel === 'proves' ? 'arrow-proves' : 'arrow') + ')');
    svg.appendChild(line);
  });

  function truncate(s, n) {
    s = s || '';
    if (s.length <= n) return s;
    return s.slice(0, n - 1) + '\u2026';
  }
  function fillFor(n) {
    if (n.kind === 'end' && n.state === 'done') return '#16a34a';
    return kindFill[n.kind] || '#c8ccd0';
  }
  nodes.forEach(function (n) {
    var p = pos[n.local_id];
    if (!p) return;
    var g = document.createElementNS('http://www.w3.org/2000/svg', 'g');
    g.setAttribute('class', 'node');
    g.setAttribute('data-id', n.local_id);
    g.addEventListener('click', function () { showDetail(n.local_id); });
    var fill = fillFor(n);
    var stroke = stateStroke[n.state] || '#6b7280';
    var rect = document.createElementNS('http://www.w3.org/2000/svg', 'rect');
    rect.setAttribute('x', p.x);
    rect.setAttribute('y', p.y);
    rect.setAttribute('width', nodeW);
    rect.setAttribute('height', nodeH);
    rect.setAttribute('rx', 7);
    rect.setAttribute('fill', fill);
    rect.setAttribute('stroke', stroke);
    if (n.state === 'open') rect.setAttribute('stroke-dasharray', '4 3');
    if (n.state === 'invalidated') rect.setAttribute('stroke-dasharray', '2 3');
    g.appendChild(rect);
    var tc = darkText[n.kind] ? '#1f2328' : '#ffffff';
    var t1 = document.createElementNS('http://www.w3.org/2000/svg', 'text');
    t1.setAttribute('x', p.x + 8);
    t1.setAttribute('y', p.y + 16);
    t1.setAttribute('fill', tc);
    t1.setAttribute('font-size', 11);
    t1.setAttribute('font-weight', 600);
    t1.textContent = n.local_id + ' · ' + n.kind;
    g.appendChild(t1);
    var t2 = document.createElementNS('http://www.w3.org/2000/svg', 'text');
    t2.setAttribute('x', p.x + 8);
    t2.setAttribute('y', p.y + 32);
    t2.setAttribute('fill', tc);
    t2.setAttribute('font-size', 12);
    t2.textContent = truncate(n.summary || '(no summary)', 44);
    g.appendChild(t2);
    var t3 = document.createElementNS('http://www.w3.org/2000/svg', 'text');
    t3.setAttribute('x', p.x + 8);
    t3.setAttribute('y', p.y + 48);
    t3.setAttribute('fill', tc);
    t3.setAttribute('font-size', 10);
    t3.setAttribute('opacity', 0.85);
    t3.textContent = n.state + (n.exec_state ? '/' + n.exec_state : '') + (n.priority ? ' · p' + n.priority : '');
    g.appendChild(t3);
    svg.appendChild(g);
  });

  function fmtTime(t) {
    return t ? t.replace('T', ' ').slice(0, 19) : '-';
  }
  function showDetail(id) {
    var n = byId[id];
    if (!n) return;
    document.getElementById('d-head').textContent = n.local_id + ' · ' + n.kind + ' · ' + n.state;
    document.getElementById('d-meta').textContent = (n.origin || '-') + ' · priority ' + (n.priority || 0);
    document.getElementById('d-times').textContent = fmtTime(n.created_at) + ' / ' + fmtTime(n.completed_at);
    document.getElementById('d-summary').textContent = n.summary || '';
    document.getElementById('d-detail').textContent = n.detail || '';
    document.getElementById('d-extra').textContent = JSON.stringify(n.extra || {}, null, 2);
  }
})();
</script>
</body>
</html>
`
