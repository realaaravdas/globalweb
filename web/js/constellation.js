// 3D constellation: force layout + WebGPU (WebGL2 fallback) rendering.
//
// Visual encoding
//   * distance from the root  = how strongly the page is related to it
//                               (best path through the link graph)
//   * distance between nodes  = strength of the direct link (spring length)
//   * node size               = importance (page views, languages, size)
//   * line thickness/brightness = link strength
//   * colour                  = kind of topic (person, place, ...)
import * as THREE from 'three';
import { OrbitControls } from '/lib/three/examples/jsm/controls/OrbitControls.js';

export const TYPE_COLORS = {
  person: '#2fb5e8', place: '#6cc04a', org: '#9a86e8', work: '#f2b134', event: '#ee6a5b',
  being: '#2bb8a3', concept: '#5b8def', thing: '#8fa3bb', time: '#c9a96a', other: '#a9b5c6',
};

const MAX_NODES = 1024;
const MAX_EDGES = 6000;
const _color = new THREE.Color();
const _m = new THREE.Matrix4();
const _q = new THREE.Quaternion();
const _v1 = new THREE.Vector3();
const _v2 = new THREE.Vector3();
const _up = new THREE.Vector3(0, 1, 0);
const _s = new THREE.Vector3();
const _mid = new THREE.Vector3();
const _steel = new THREE.Color('#7f9cc4');
const _path = new THREE.Color('#ffc857');
const MAX_PATH = 64;

function glowTexture() {
  const c = document.createElement('canvas');
  c.width = c.height = 128;
  const g = c.getContext('2d');
  const grad = g.createRadialGradient(64, 64, 0, 64, 64, 64);
  grad.addColorStop(0, 'rgba(255,255,255,1)');
  grad.addColorStop(0.18, 'rgba(255,255,255,0.55)');
  grad.addColorStop(0.5, 'rgba(255,255,255,0.12)');
  grad.addColorStop(1, 'rgba(255,255,255,0)');
  g.fillStyle = grad;
  g.fillRect(0, 0, 128, 128);
  const t = new THREE.CanvasTexture(c);
  t.colorSpace = THREE.SRGBColorSpace;
  return t;
}

export class Constellation {
  static async create(container, handlers = {}) {
    const c = new Constellation(container, handlers);
    await c.init();
    return c;
  }

  constructor(container, handlers) {
    this.container = container;
    this.h = handlers;
    this.nodes = [];
    this.edges = [];
    this.index = new Map();
    this.adj = new Map();
    this.rootId = null;
    this.selectedId = null;
    this.hoverId = null;
    this.hiddenTypes = new Set();
    this.minWeight = 0;
    this.alpha = 1;
    this.dirty = true;
    this.strengthDirty = true;
    this.showAll = false; // false = branch view: backbone links, grouped branches
    this.paused = false;
    this.tween = null;
    this.pointer = { x: -1, y: -1, down: null, inside: false };
    this.labelPool = [];
    this.backend = '?';
    this.fps = 0;
  }

  async init() {
    const params = new URLSearchParams(location.search);
    const r = new THREE.WebGPURenderer({ antialias: true, forceWebGL: params.has('webgl') });
    this.renderer = r;
    r.setPixelRatio(Math.min(window.devicePixelRatio || 1, 2));
    r.setClearColor(0x060d19, 1);
    this.container.appendChild(r.domElement);
    r.domElement.className = 'gl';
    await r.init();
    this.backend = r.backend && r.backend.isWebGPUBackend ? 'WebGPU' : 'WebGL2';

    this.scene = new THREE.Scene();
    this.camera = new THREE.PerspectiveCamera(55, 1, 0.5, 4000);
    this.camera.position.set(0, 60, 190);
    this.controls = new OrbitControls(this.camera, r.domElement);
    this.controls.enableDamping = true;
    this.controls.dampingFactor = 0.07;
    this.controls.minDistance = 8;
    this.controls.maxDistance = 1500;
    this.controls.autoRotateSpeed = 0.5;

    this.buildStars();

    // Nodes: one instanced sphere mesh.
    const sphere = new THREE.SphereGeometry(1, 20, 14);
    this.nodeMesh = new THREE.InstancedMesh(sphere, new THREE.MeshBasicMaterial(), MAX_NODES);
    this.nodeMesh.instanceMatrix.setUsage(THREE.DynamicDrawUsage);
    this.nodeMesh.frustumCulled = false;
    this.nodeMesh.count = 0;
    for (let i = 0; i < MAX_NODES; i++) this.nodeMesh.setColorAt(i, _color.set('#ffffff'));
    this.scene.add(this.nodeMesh);

    // Edges: instanced thin cylinders so thickness can encode strength.
    const cyl = new THREE.CylinderGeometry(1, 1, 1, 6, 1, true);
    const em = new THREE.MeshBasicMaterial({
      transparent: true, blending: THREE.AdditiveBlending, depthWrite: false, side: THREE.DoubleSide,
    });
    this.edgeMesh = new THREE.InstancedMesh(cyl, em, MAX_EDGES);
    this.edgeMesh.instanceMatrix.setUsage(THREE.DynamicDrawUsage);
    this.edgeMesh.frustumCulled = false;
    this.edgeMesh.count = 0;
    this.edgeMesh.renderOrder = 1;
    for (let i = 0; i < MAX_EDGES; i++) this.edgeMesh.setColorAt(i, _color.set('#000000'));
    this.scene.add(this.edgeMesh);

    // Animated route from the hovered node back to the root, drawn on top of
    // the normal edges, with a dot that keeps travelling along it.
    const pm = new THREE.MeshBasicMaterial({ color: _path, transparent: true, depthTest: false, depthWrite: false });
    this.pathMesh = new THREE.InstancedMesh(cyl, pm, MAX_PATH);
    this.pathMesh.instanceMatrix.setUsage(THREE.DynamicDrawUsage);
    this.pathMesh.frustumCulled = false;
    this.pathMesh.count = 0;
    this.pathMesh.renderOrder = 2;
    this.scene.add(this.pathMesh);
    this.pathDot = new THREE.Mesh(sphere, new THREE.MeshBasicMaterial({ color: '#fff3d0', transparent: true, depthTest: false, depthWrite: false }));
    this.pathDot.frustumCulled = false;
    this.pathDot.visible = false;
    this.pathDot.renderOrder = 3;
    this.scene.add(this.pathDot);
    this.path = [];
    this.pathKey = '';
    this.pathStart = 0;
    this.pathFor = null;

    // Glow halos.
    this.glowTex = glowTexture();
    this.halos = [];

    this.labelLayer = document.createElement('div');
    this.labelLayer.className = 'labels';
    this.container.appendChild(this.labelLayer);

    this.bindEvents();
    new ResizeObserver(() => this.resize()).observe(this.container);
    this.resize();
    let last = performance.now();
    r.setAnimationLoop((t) => {
      const dt = t - last;
      last = t;
      this.fps = this.fps * 0.9 + (1000 / Math.max(dt, 1)) * 0.1;
      this.frame(dt);
    });
  }

  buildStars() {
    const n = 700;
    const pos = new Float32Array(n * 3);
    const col = new Float32Array(n * 3);
    for (let i = 0; i < n; i++) {
      const u = Math.random() * 2 - 1, th = Math.random() * Math.PI * 2;
      const rad = 900 + Math.random() * 1500, s = Math.sqrt(1 - u * u);
      pos.set([rad * s * Math.cos(th), rad * u, rad * s * Math.sin(th)], i * 3);
      const b = 0.25 + Math.random() * 0.75, tint = Math.random();
      col.set([b * (0.8 + 0.2 * tint), b * 0.9, b * (1 - 0.25 * tint)], i * 3);
    }
    const g = new THREE.BufferGeometry();
    g.setAttribute('position', new THREE.BufferAttribute(pos, 3));
    g.setAttribute('color', new THREE.BufferAttribute(col, 3));
    const m = new THREE.PointsMaterial({ size: 2, sizeAttenuation: false, vertexColors: true, transparent: true, opacity: 0.55, depthWrite: false });
    this.stars = new THREE.Points(g, m);
    this.stars.frustumCulled = false;
    this.scene.add(this.stars);
  }

  resize() {
    const w = Math.max(this.container.clientWidth, 1), h = Math.max(this.container.clientHeight, 1);
    this.w = w; this.h_ = h;
    this.renderer.setSize(w, h);
    this.camera.aspect = w / h;
    this.camera.updateProjectionMatrix();
  }

  // ------------------------------------------------------------- data

  clear() {
    this.nodes = []; this.edges = []; this.index.clear(); this.adj.clear();
    this.rootId = this.selectedId = this.hoverId = null;
    for (const hl of this.halos) hl.visible = false;
    for (const l of this.labelPool) l.style.display = 'none';
    this.nodeMesh.count = 0; this.edgeMesh.count = 0;
    this.path = []; this.pathKey = ''; this.pathFor = null;
    if (this.pathMesh) { this.pathMesh.count = 0; this.pathDot.visible = false; }
    this.alpha = 1; this.dirty = true; this.strengthDirty = true;
    this.h.onChange?.();
  }

  has(id) { return this.index.has(id); }
  get(id) { return this.index.get(id); }
  degree(id) { return (this.adj.get(id) || []).length; }

  addNode(data, depth = 0, parentId = null) {
    if (this.index.has(data.title) || this.nodes.length >= MAX_NODES) return null;
    const p = parentId ? this.index.get(parentId) : null;
    const rnd = () => (Math.random() - 0.5);
    const n = {
      id: data.title, data, depth, i: this.nodes.length,
      x: p ? p.x + rnd() * 18 : 0, y: p ? p.y + rnd() * 18 : 0, z: p ? p.z + rnd() * 18 : 0,
      vx: 0, vy: 0, vz: 0, pinned: false, strength: 0,
      r: 0.9 + Math.pow(data.importance || 0, 0.8) * 3.6,
      color: new THREE.Color(TYPE_COLORS[data.type] || TYPE_COLORS.other),
      sx: 0, sy: 0, sz: 0, sr: 0, visible: true, born: performance.now(),
    };
    if (!p) { n.x = rnd() * 40; n.y = rnd() * 40; n.z = rnd() * 40; }
    n.parent = p ? p.id : null;
    n.branch = !p ? null : p.id === this.rootId ? n.id : p.branch;
    this.nodes.push(n);
    this.index.set(n.id, n);
    this.adj.set(n.id, []);
    const sp = new THREE.Sprite(new THREE.SpriteMaterial({
      map: this.glowTex, color: n.color, transparent: true, blending: THREE.AdditiveBlending, depthWrite: false, opacity: 0.3,
    }));
    sp.frustumCulled = false;
    this.scene.add(sp);
    this.halos[n.i] = sp;
    n.halo = sp;
    this.alpha = Math.max(this.alpha, 0.7);
    this.dirty = this.strengthDirty = true;
    this.h.onChange?.();
    return n;
  }

  addEdge(a, b, w, meta = {}) {
    const na = this.index.get(a), nb = this.index.get(b);
    if (!na || !nb || a === b || this.edges.length >= MAX_EDGES) return null;
    if ((this.adj.get(a) || []).some((e) => e.other === b)) return null;
    const e = { a: na, b: nb, w: Math.max(0.02, Math.min(1, w || 0.1)), ...meta, i: this.edges.length };
    this.edges.push(e);
    this.adj.get(a).push({ other: b, e });
    this.adj.get(b).push({ other: a, e });
    this.alpha = Math.max(this.alpha, 0.5);
    this.dirty = this.strengthDirty = true;
    this.h.onChange?.();
    return e;
  }

  neighbors(id) {
    return (this.adj.get(id) || []).map(({ other, e }) => ({ node: this.index.get(other), edge: e }))
      .sort((x, y) => y.edge.w - x.edge.w);
  }

  setRoot(id) { this.rootId = id; this.strengthDirty = true; this.alpha = 1; }

  // Relation of every node to the root: the strongest path, where a path's
  // strength is the product of its link strengths (Dijkstra on -ln w).
  computeStrength() {
    this.strengthDirty = false;
    const root = this.index.get(this.rootId);
    for (const n of this.nodes) n.strength = 0;
    if (!root) return;
    const dist = new Map([[root.id, 0]]);
    const done = new Set();
    const heap = [[0, root.id]];
    while (heap.length) {
      let bi = 0;
      for (let i = 1; i < heap.length; i++) if (heap[i][0] < heap[bi][0]) bi = i;
      const [d, id] = heap.splice(bi, 1)[0];
      if (done.has(id)) continue;
      done.add(id);
      for (const { other, e } of this.adj.get(id)) {
        const nd = d - Math.log(e.w);
        if (nd < (dist.get(other) ?? Infinity)) { dist.set(other, nd); heap.push([nd, other]); }
      }
    }
    for (const n of this.nodes) n.strength = dist.has(n.id) ? Math.exp(-dist.get(n.id)) : 0;
    root.strength = 1;
  }

  // Fewest-hop route from a node to the root (ties go to the stronger links),
  // using only what is currently visible. Returns nodes from id to the root.
  pathToRoot(id) {
    if (!id || !this.rootId || id === this.rootId) return [];
    const cost = new Map([[this.rootId, 0]]);
    const prev = new Map();
    const done = new Set();
    const queue = [this.rootId];
    while (queue.length) {
      let bi = 0;
      for (let i = 1; i < queue.length; i++) if (cost.get(queue[i]) < cost.get(queue[bi])) bi = i;
      const [cur] = queue.splice(bi, 1);
      if (cur === id) break;
      if (done.has(cur)) continue;
      done.add(cur);
      for (const { other, e } of this.adj.get(cur) || []) {
        if (done.has(other) || e.w < this.minWeight || !this.isVisible(this.index.get(other))) continue;
        const c = cost.get(cur) + 1000 - Math.log(e.w); // a hop outweighs any strength
        if (c < (cost.get(other) ?? Infinity)) { cost.set(other, c); prev.set(other, cur); queue.push(other); }
      }
    }
    if (!prev.has(id)) return [];
    const out = [this.index.get(id)];
    for (let cur = id; prev.has(cur) && out.length <= MAX_PATH; ) { cur = prev.get(cur); out.push(this.index.get(cur)); }
    return out;
  }

  updatePath(now) {
    const key = this.hoverId ? [this.hoverId, this.rootId, this.edges.length, this.minWeight, ...this.hiddenTypes].join('|') : '';
    if (key !== this.pathKey) {
      this.pathKey = key;
      this.path = this.pathToRoot(this.hoverId);
      // Restart the drawing only for a new target, not when the map grows.
      if (this.pathFor !== this.hoverId) { this.pathFor = this.hoverId; this.pathStart = now; }
    }
    const hops = this.path.length - 1;
    if (hops < 1) { this.pathMesh.count = 0; this.pathDot.visible = false; return; }
    const still = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
    const duration = Math.min(1100, 260 * hops);
    const drawn = still ? hops : Math.min(1, (now - this.pathStart) / duration) * hops;
    let count = 0;
    for (let i = 0; i < hops && i < drawn; i++) {
      const p = this.path[i], q = this.path[i + 1];
      _v1.set(p.x, p.y, p.z); _v2.set(q.x, q.y, q.z);
      _v2.lerpVectors(_v1, _v2, Math.min(1, drawn - i));
      const len = _v1.distanceTo(_v2) || 0.01;
      _q.setFromUnitVectors(_up, _s.copy(_v2).sub(_v1).normalize());
      _mid.copy(_v1).lerp(_v2, 0.5);
      _m.compose(_mid, _q, _s.set(0.42, len, 0.42));
      this.pathMesh.setMatrixAt(count++, _m);
    }
    this.pathMesh.count = count;
    this.pathMesh.instanceMatrix.needsUpdate = true;

    // The dot leads the line while drawing, then loops towards the root.
    const drawing = drawn < hops;
    const at = drawing ? drawn : (((now - this.pathStart - duration) / (duration * 1.4)) % 1) * hops;
    const i = Math.min(hops - 1, Math.max(0, Math.floor(at)));
    const a = this.path[i], b = this.path[i + 1], f = Math.min(1, Math.max(0, at - i));
    this.pathDot.position.set(a.x + (b.x - a.x) * f, a.y + (b.y - a.y) * f, a.z + (b.z - a.z) * f);
    this.pathDot.scale.setScalar(1.1);
    this.pathDot.visible = !still;
  }

  // ------------------------------------------------------------- state

  select(id) {
    this.selectedId = id && this.index.has(id) ? id : null;
    this.dirty = true;
    this.h.onSelect?.(this.selectedId ? this.index.get(id) : null);
  }

  setTypeHidden(type, hidden) {
    if (hidden) this.hiddenTypes.add(type); else this.hiddenTypes.delete(type);
    this.dirty = true;
  }
  setMinWeight(w) { this.minWeight = w; this.dirty = true; }
  setShowAll(on) { this.showAll = on; this.dirty = true; this.alpha = 1; }

  isBackbone(e) { return e.a.parent === e.b.id || e.b.parent === e.a.id; }

  // One direction per first-level branch: a ring facing the default camera,
  // alternating front and back so neighbouring branches do not overlap.
  branchDirections() {
    const ids = this.nodes.filter((n) => n.branch === n.id).map((n) => n.id);
    return new Map(ids.map((id, i) => {
      const t = (i / ids.length) * Math.PI * 2, z = i % 2 ? 0.4 : -0.4;
      const len = Math.hypot(1, z);
      return [id, { x: Math.cos(t) / len, y: Math.sin(t) / len, z: z / len }];
    }));
  }

  setAutoRotate(on) { this.controls.autoRotate = on; }
  setPaused(p) { this.paused = p; }
  reheat() { this.alpha = 1; }
  pin(id, on) { const n = this.index.get(id); if (n) { n.pinned = on; this.dirty = true; } }

  focus(id, dist) {
    const n = this.index.get(id);
    if (!n) return;
    const target = new THREE.Vector3(n.x, n.y, n.z);
    const dir = this.camera.position.clone().sub(this.controls.target).normalize();
    const d = dist || Math.max(40, n.r * 9);
    this.tween = {
      t: 0, fromT: this.controls.target.clone(), toT: target,
      fromP: this.camera.position.clone(), toP: target.clone().addScaledVector(dir, d), id,
    };
  }

  resetView() {
    const root = this.index.get(this.rootId);
    const t = root ? new THREE.Vector3(root.x, root.y, root.z) : new THREE.Vector3();
    let ext = 60;
    for (const n of this.nodes) ext = Math.max(ext, Math.hypot(n.x - t.x, n.y - t.y, n.z - t.z));
    this.tween = {
      t: 0, fromT: this.controls.target.clone(), toT: t,
      fromP: this.camera.position.clone(), toP: t.clone().add(new THREE.Vector3(0, ext * 0.35, ext * 1.9)),
    };
  }

  // ------------------------------------------------------------- physics

  isVisible(n) { return !this.hiddenTypes.has(n.data.type) || n.id === this.rootId; }

  simulate() {
    const nodes = this.nodes, n = nodes.length;
    if (n < 2 || this.alpha < 0.012) return;
    const a = this.alpha;
    for (let i = 0; i < n; i++) {
      const p = nodes[i];
      for (let j = i + 1; j < n; j++) {
        const q = nodes[j];
        let dx = p.x - q.x, dy = p.y - q.y, dz = p.z - q.z;
        let d2 = dx * dx + dy * dy + dz * dz;
        if (d2 > 22000) continue;
        if (d2 < 0.01) { dx = Math.random() - 0.5; dy = Math.random() - 0.5; dz = Math.random() - 0.5; d2 = 0.5; }
        const d = Math.sqrt(d2), min = p.r + q.r + 4;
        let f = (70 * p.r * q.r) / d2;
        if (d < min) f += (min - d) * 0.9;
        f = (f / d) * a;
        dx *= f; dy *= f; dz *= f;
        p.vx += dx; p.vy += dy; p.vz += dz;
        q.vx -= dx; q.vy -= dy; q.vz -= dz;
      }
    }
    for (const e of this.edges) {
      const p = e.a, q = e.b;
      const dx = q.x - p.x, dy = q.y - p.y, dz = q.z - p.z;
      const d = Math.sqrt(dx * dx + dy * dy + dz * dz) || 0.01;
      const rest = 12 + p.r + q.r + (1 - e.w) * 62;
      const cross = !this.showAll && p.branch && q.branch && p.branch !== q.branch;
      const k = (0.012 + 0.05 * e.w) * (d - rest) / d * a * (cross ? 0.03 : 1);
      p.vx += dx * k; p.vy += dy * k; p.vz += dz * k;
      q.vx -= dx * k; q.vy -= dy * k; q.vz -= dz * k;
    }
    const root = this.index.get(this.rootId);
    const dirs = this.showAll ? null : this.branchDirections();
    for (const p of nodes) {
      if (p === root) continue;
      // Radial force: the weaker the relation to the root, the farther out.
      const rx = p.x - (root ? root.x : 0), ry = p.y - (root ? root.y : 0), rz = p.z - (root ? root.z : 0);
      const rd = Math.sqrt(rx * rx + ry * ry + rz * rz) || 0.01;
      const s = Math.pow(p.strength, 0.55);
      const target = 22 + (1 - s) * 110 + (p.strength === 0 ? 40 : 0);
      const k = 0.02 * (target - rd) / rd * a;
      p.vx += rx * k; p.vy += ry * k; p.vz += rz * k;
      const dir = dirs?.get(p.branch);
      if (dir) { // swing towards the branch's sector, keeping the distance
        const pull = 0.06 * a;
        p.vx += (dir.x * rd - rx) * pull; p.vy += (dir.y * rd - ry) * pull; p.vz += (dir.z * rd - rz) * pull;
      }
    }
    for (const p of nodes) {
      if (p.pinned || p === root) { p.vx = p.vy = p.vz = 0; continue; }
      p.vx *= 0.78; p.vy *= 0.78; p.vz *= 0.78;
      const sp = Math.hypot(p.vx, p.vy, p.vz);
      if (sp > 8) { const c = 8 / sp; p.vx *= c; p.vy *= c; p.vz *= c; }
      p.x += p.vx; p.y += p.vy; p.z += p.vz;
    }
    if (root && !root.pinned) { root.x *= 0.9; root.y *= 0.9; root.z *= 0.9; }
    this.alpha *= 0.992;
  }

  // ------------------------------------------------------------- render

  frame(dt) {
    if (this.strengthDirty) this.computeStrength();
    if (!this.paused) this.simulate();
    if (this.tween) this.stepTween(dt);
    this.controls.update();
    this.updatePath(performance.now());
    this.updateInstances();
    this.updateLabels();
    this.stars.rotation.y += 0.00004 * dt;
    this.renderer.render(this.scene, this.camera);
  }

  stepTween(dt) {
    const tw = this.tween;
    tw.t = Math.min(1, tw.t + dt / 900);
    const k = 1 - Math.pow(1 - tw.t, 3);
    if (tw.id) { // follow a moving target
      const n = this.index.get(tw.id);
      if (n) tw.toP.add(_v1.set(n.x, n.y, n.z).sub(tw.toT)); if (n) tw.toT.set(n.x, n.y, n.z);
    }
    this.controls.target.lerpVectors(tw.fromT, tw.toT, k);
    this.camera.position.lerpVectors(tw.fromP, tw.toP, k);
    if (tw.t >= 1) this.tween = null;
  }

  // The node whose links are being highlighted. In branch view the root does
  // not count unless hovered, so the resting map shows the backbone.
  focusId() {
    if (this.hoverId) return this.hoverId;
    return !this.showAll && this.selectedId === this.rootId ? null : this.selectedId;
  }

  dimmedSet() {
    const focus = this.focusId();
    if (!focus) return null;
    const s = new Set([focus]);
    for (const { other } of this.adj.get(focus) || []) s.add(other);
    for (const n of this.path || []) s.add(n.id);
    return s;
  }

  updateInstances() {
    const nodes = this.nodes, now = performance.now();
    const lit = this.dimmedSet();
    const focus = this.focusId();
    this.nodeMesh.count = nodes.length;
    for (const n of nodes) {
      n.visible = this.isVisible(n);
      const born = Math.min(1, (now - n.born) / 600);
      const grow = n.visible ? 1 - Math.pow(1 - born, 3) : 0;
      let scale = n.r * grow;
      if (n.id === this.rootId) scale *= 1.45;
      if (n.id === this.selectedId) scale *= 1.2;
      _m.compose(_v1.set(n.x, n.y, n.z), _q.identity(), _s.set(scale, scale, scale));
      this.nodeMesh.setMatrixAt(n.i, _m);
      const dim = lit && !lit.has(n.id) ? 0.22 : 1;
      _color.copy(n.color).multiplyScalar(dim * (n.id === focus ? 1.35 : 1));
      this.nodeMesh.setColorAt(n.i, _color);
      const hs = scale * (n.id === focus ? 4.6 : 3.2);
      n.halo.position.set(n.x, n.y, n.z);
      n.halo.scale.set(hs, hs, 1);
      n.halo.visible = n.visible && grow > 0.01;
      n.halo.material.opacity = (0.08 + 0.22 * (n.data.importance || 0)) * dim * (n.id === this.rootId ? 1.8 : 1);
    }
    this.nodeMesh.instanceMatrix.needsUpdate = true;
    this.nodeMesh.instanceColor.needsUpdate = true;

    let ei = 0;
    for (const e of this.edges) {
      const p = e.a, q = e.b;
      const on = p.visible && q.visible && e.w >= this.minWeight;
      _v1.set(p.x, p.y, p.z); _v2.set(q.x, q.y, q.z);
      const len = _v1.distanceTo(_v2) || 0.01;
      const touching = focus && (p.id === focus || q.id === focus);
      const thick = on ? (0.05 + e.w * 0.3) * (touching ? 1.8 : 1) : 0;
      _q.setFromUnitVectors(_up, _s.copy(_v2).sub(_v1).normalize());
      _mid.copy(_v1).lerp(_v2, 0.5);
      _m.compose(_mid, _q, _s.set(thick, len, thick));
      this.edgeMesh.setMatrixAt(ei, _m);
      let b = 0.12 + 0.88 * e.w;
      if (this.showAll) {
        if (focus) b *= touching ? 1.9 : 0.12;
        else if (e.mutual) b *= 1.3;
      } else if (touching) b *= 1.9;
      else if (this.isBackbone(e)) b = (0.45 + 0.55 * e.w) * (focus ? 0.2 : 1);
      else b *= focus ? 0.025 : 0.09; // cross-links stay, only quieter
      _color.copy(p.color).lerp(q.color, 0.5).lerp(_steel, 0.55).multiplyScalar(b * 0.7);
      this.edgeMesh.setColorAt(ei, _color);
      ei++;
    }
    this.edgeMesh.count = ei;
    this.edgeMesh.instanceMatrix.needsUpdate = true;
    this.edgeMesh.instanceColor.needsUpdate = true;
  }

  // Project nodes to the screen for labels and picking.
  project() {
    const cam = this.camera, w = this.w, h = this.h_;
    cam.updateMatrixWorld();
    const f = h / (2 * Math.tan((cam.fov * Math.PI) / 360));
    for (const n of this.nodes) {
      _v1.set(n.x, n.y, n.z).project(cam);
      n.sx = (_v1.x * 0.5 + 0.5) * w;
      n.sy = (-_v1.y * 0.5 + 0.5) * h;
      n.sz = _v1.z;
      const dist = cam.position.distanceTo(_v2.set(n.x, n.y, n.z));
      n.sr = (n.r * (n.id === this.rootId ? 1.45 : 1) * f) / Math.max(dist, 0.1);
      n.front = _v1.z < 1 && _v1.z > -1;
    }
  }

  labelEl(i) {
    let el = this.labelPool[i];
    if (!el) {
      el = document.createElement('div');
      el.className = 'label';
      this.labelLayer.appendChild(el);
      this.labelPool[i] = el;
    }
    return el;
  }

  updateLabels() {
    this.project();
    const want = [];
    const lit = this.dimmedSet();
    for (const n of this.nodes) {
      if (!n.visible || !n.front || n.sx < -50 || n.sx > this.w + 50 || n.sy < -20 || n.sy > this.h_ + 20) continue;
      let score = (n.data.importance || 0) * 2 + n.sr * 0.05 - n.sz * 2;
      if (n.id === this.rootId) score += 100;
      if (n.id === this.selectedId || n.id === this.hoverId) score += 200;
      if (n.pinned) score += 50;
      if (lit && lit.has(n.id)) score += 20;
      if (!this.showAll && n.id !== this.rootId) {
        if (n.parent === this.rootId) score += 100;
        else if (n.sr < 7.5 && !n.pinned && n.id !== this.selectedId && !lit?.has(n.id)) continue;
      }
      want.push([score, n]);
    }
    want.sort((a, b) => b[0] - a[0]);
    const budget = Math.max(8, Math.min(40, Math.floor((this.w * this.h_) / 38000)));
    const taken = [];
    let used = 0;
    for (const [score, n] of want) {
      if (used >= budget && score < 100) break;
      const wpx = Math.min(n.id.length, 28) * 6.4 + 10, top = n.sy - n.sr - 22;
      const box = [n.sx - wpx / 2, top, n.sx + wpx / 2, top + 16];
      if (score < 100 && taken.some((b) => !(box[2] < b[0] || box[0] > b[2] || box[3] < b[1] || box[1] > b[3]))) continue;
      taken.push(box);
      const el = this.labelEl(used++);
      if (el.textContent !== n.id) el.textContent = n.id;
      el.style.display = 'block';
      el.style.transform = `translate(${n.sx.toFixed(1)}px, ${top.toFixed(1)}px) translateX(-50%)`;
      const dim = lit && !lit.has(n.id);
      el.style.opacity = dim ? 0.25 : !this.showAll && n.parent === this.rootId ? 1 : Math.max(0.45, 1 - (n.sz - 0.9) * 8).toFixed(2);
      el.className = 'label' + (n.id === this.rootId ? ' root' : '') + (n.id === this.selectedId ? ' sel' : '') + (n.id === this.hoverId ? ' hov' : '');
    }
    for (let i = used; i < this.labelPool.length; i++) this.labelPool[i].style.display = 'none';
  }

  pick(x, y) {
    let best = null, bd = Infinity;
    for (const n of this.nodes) {
      if (!n.visible || !n.front) continue;
      const d = Math.hypot(n.sx - x, n.sy - y), reach = Math.max(9, n.sr * 1.1);
      if (d < reach && d - n.sr * 0.3 < bd) { bd = d - n.sr * 0.3; best = n; }
    }
    return best;
  }

  // ------------------------------------------------------------- input

  bindEvents() {
    const el = this.renderer.domElement;
    el.addEventListener('pointermove', (e) => {
      const r = el.getBoundingClientRect();
      this.pointer.x = e.clientX - r.left; this.pointer.y = e.clientY - r.top;
      if (e.buttons) return;
      const n = this.pick(this.pointer.x, this.pointer.y);
      const id = n ? n.id : null;
      if (id !== this.hoverId) {
        this.hoverId = id;
        el.style.cursor = id ? 'pointer' : '';
        this.h.onHover?.(n, e);
      } else if (n) this.h.onHover?.(n, e);
    });
    el.addEventListener('pointerleave', () => {
      if (this.hoverId) { this.hoverId = null; this.h.onHover?.(null); }
    });
    el.addEventListener('pointerdown', (e) => { this.pointer.down = { x: e.clientX, y: e.clientY }; });
    el.addEventListener('pointerup', (e) => {
      const d = this.pointer.down;
      this.pointer.down = null;
      if (!d || Math.hypot(e.clientX - d.x, e.clientY - d.y) > 4) return;
      const r = el.getBoundingClientRect();
      const n = this.pick(e.clientX - r.left, e.clientY - r.top);
      this.select(n ? n.id : null);
    });
    el.addEventListener('dblclick', (e) => {
      const r = el.getBoundingClientRect();
      const n = this.pick(e.clientX - r.left, e.clientY - r.top);
      if (n) this.h.onOpen?.(n);
    });
  }

  // ------------------------------------------------------------- export

  screenshot() {
    this.renderer.render(this.scene, this.camera);
    return new Promise((res) => this.renderer.domElement.toBlob((b) => res(b), 'image/png'));
  }

  toJSON() {
    return {
      root: this.rootId,
      nodes: this.nodes.map((n) => ({ ...n.data, depth: n.depth, relation: +n.strength.toFixed(4), position: [n.x, n.y, n.z].map((v) => +v.toFixed(2)) })),
      edges: this.edges.map((e) => ({ source: e.a.id, target: e.b.id, weight: e.w, zone: e.zone, mutual: !!e.mutual })),
    };
  }
}
