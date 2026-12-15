// SPDX-FileCopyrightText: 2026 Giacomo Leidi
// SPDX-License-Identifier: AGPL-3.0-or-later

// An ES module (strict by default).  MapLibre is imported dynamically so
// that the list still works when it is not installed.

const STYLE_URL = 'https://tiles.openfreemap.org/styles/liberty';
const SOURCE_LABELS = { immobiliare: 'immobiliare.it', idealista: 'idealista.it', casa: 'casa.it' };
const SOURCE_COLORS = { immobiliare: '#1a7f64', idealista: '#b8457a', casa: '#2f6fbf' };
const FLOOR_LABELS = { T: 'piano terra', R: 'piano rialzato', S: 'seminterrato' };

const form = document.getElementById('filters');
const results = document.getElementById('results');
const count = document.getElementById('count');
const statusLine = document.getElementById('status');
const refreshButton = document.getElementById('refresh');

let maplibregl = null;
let map = null;
let mapReady = false;
let listings = [];
let highlighted = null; // key of the highlighted listing
let wasRunning = false;
let statusTimer = null;

const keyOf = (l) => `${l.source}:${l.source_id}`;
const euro = new Intl.NumberFormat('it-IT', { style: 'currency', currency: 'EUR', maximumFractionDigits: 0 });
const dateTime = new Intl.DateTimeFormat('it-IT', { dateStyle: 'short', timeStyle: 'short' });

function el(tag, props = {}, ...children) {
  const e = document.createElement(tag);
  Object.assign(e, props);
  for (const c of children) {
    if (c != null && c !== false) e.append(c);
  }
  return e;
}

function debounce(fn, ms) {
  let t;
  return (...args) => {
    clearTimeout(t);
    t = setTimeout(() => fn(...args), ms);
  };
}

// --- Filters ---------------------------------------------------------------

function filterParams() {
  const params = new URLSearchParams();
  for (const [k, v] of new FormData(form)) {
    if (String(v).trim() !== '') params.set(k, String(v).trim());
  }
  return params;
}

function restoreFilters() {
  const params = new URLSearchParams(location.search);
  for (const [k, v] of params) {
    const input = form.elements.namedItem(k);
    if (!input) continue;
    if (input.type === 'checkbox') input.checked = v === 'true';
    else input.value = v;
  }
}

async function loadListings() {
  const params = filterParams();
  history.replaceState(null, '', params.toString() ? `?${params}` : location.pathname);
  try {
    const resp = await fetch(`/api/listings?${params}`);
    const body = await resp.json();
    if (!resp.ok) throw new Error(body.error || resp.statusText);
    listings = body.listings;
    render();
  } catch (err) {
    count.value = '';
    results.replaceChildren(el('li', { className: 'error', textContent: `Errore: ${err.message}` }));
  }
}

// --- List ------------------------------------------------------------------

function floorText(l) {
  if (!l.floor) return l.floor_raw || null;
  return FLOOR_LABELS[l.floor] || `${l.floor}° piano`;
}

function facts(l) {
  const parts = [];
  if (l.surface_m2 != null) parts.push(`${l.surface_m2} m²`);
  if (l.rooms != null) parts.push(l.rooms === 1 ? '1 locale' : `${l.rooms} locali`);
  const f = floorText(l);
  if (f) parts.push(f);
  return parts.join(' · ');
}

function place(l) {
  const where = [l.comune || 'comune sconosciuto'];
  if (l.province) where[0] += ` (${l.province})`;
  if (l.altitude_m != null) where.push(`${l.altitude_m} m s.l.m.`);
  return where.join(' · ');
}

function details(l) {
  const frag = document.createDocumentFragment();
  frag.append(
    el('p', { className: 'price' },
      el('strong', { textContent: euro.format(l.price_eur) }), '/mese',
      el('span', { className: `badge source-${l.source}`, textContent: SOURCE_LABELS[l.source] || l.source }),
      l.new && el('span', { className: 'badge new', textContent: 'nuovo' }),
      l.excluded && el('span', { className: 'badge excluded', textContent: 'escluso' })),
    el('h3', { textContent: l.title }),
    el('p', { className: 'facts', textContent: facts(l) }),
    el('p', { className: 'place', textContent: place(l) }));
  if (l.address) frag.append(el('p', { className: 'address', textContent: l.address }));
  if (l.geo_precision === 'comune') {
    frag.append(el('p', { className: 'note', textContent: 'Posizione approssimata: centro del comune.' }));
  }
  frag.append(el('p', {},
    el('a', { href: l.url, target: '_blank', rel: 'noopener noreferrer', textContent: 'Vedi annuncio originale' })));
  return frag;
}

// The "Exclude" checkbox of a card.  Checking it hides the listing, unless
// "Show excluded" is on; unchecking it brings the listing back.
function excludeBox(l) {
  const box = el('input', { type: 'checkbox', checked: !!l.excluded });
  box.addEventListener('change', async () => {
    box.disabled = true;
    try {
      const resp = await fetch(
        `/api/listings/${encodeURIComponent(l.source)}/${encodeURIComponent(l.source_id)}/exclusion`,
        { method: 'POST', headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify({ excluded: box.checked }) });
      if (!resp.ok) throw new Error((await resp.json()).error || resp.statusText);
      await loadListings();
    } catch (err) {
      box.checked = !box.checked;
      box.disabled = false;
      statusLine.textContent = `Impossibile salvare l'esclusione: ${err.message}`;
    }
  });
  return el('label', { className: 'exclude' }, box, ' Exclude');
}

function render() {
  count.value = `(${listings.length})`;
  const items = listings.map((l) => {
    const key = keyOf(l);
    const article = el('article', { className: 'card' }, details(l), excludeBox(l));
    article.dataset.key = key;
    if (l.new) article.classList.add('is-new');
    if (l.excluded) article.classList.add('is-excluded');
    article.addEventListener('mouseenter', () => highlight(key, false));
    article.addEventListener('mouseleave', () => highlight(null, false));
    article.addEventListener('click', (ev) => {
      if (ev.target.closest('a, label, input')) return;
      if (l.lat != null && map) map.flyTo({ center: [l.lon, l.lat], zoom: Math.max(map.getZoom(), 14) });
    });
    return el('li', {}, article);
  });
  results.replaceChildren(...items);
  if (!listings.length) {
    results.append(el('li', { className: 'empty', textContent: 'Nessun annuncio con questi filtri.' }));
  }
  updateMap();
}

function highlight(key, scroll) {
  if (highlighted === key) return;
  if (highlighted) {
    results.querySelector(`[data-key="${CSS.escape(highlighted)}"]`)?.classList.remove('highlight');
    if (mapReady) map.setFeatureState({ source: 'listings', id: highlighted }, { hl: false });
  }
  highlighted = key;
  if (!key) return;
  const card = results.querySelector(`[data-key="${CSS.escape(key)}"]`);
  card?.classList.add('highlight');
  if (scroll) card?.scrollIntoView({ block: 'nearest', behavior: 'smooth' });
  if (mapReady) map.setFeatureState({ source: 'listings', id: key }, { hl: true });
}

// --- Map -------------------------------------------------------------------

function geojson() {
  return {
    type: 'FeatureCollection',
    features: listings.filter((l) => l.lat != null && l.lon != null).map((l) => ({
      type: 'Feature',
      geometry: { type: 'Point', coordinates: [l.lon, l.lat] },
      properties: { key: keyOf(l), source: l.source, new: !!l.new, excluded: !!l.excluded, price: l.price_eur },
    })),
  };
}

function updateMap() {
  if (mapReady) map.getSource('listings').setData(geojson());
}

async function initMap() {
  const container = document.getElementById('map');
  try {
    maplibregl = await import('/static/vendor/maplibre-gl.mjs');
  } catch (err) {
    console.warn('MapLibre:', err);
  }
  if (!maplibregl) {
    container.append(el('p', { className: 'map-missing',
      textContent: 'Mappa non disponibile: MapLibre GL JS non è installato (make vendor).' }));
    return;
  }
  map = new maplibregl.Map({
    container,
    style: STYLE_URL,
    center: [11.2, 44.5],
    zoom: 8,
  });
  map.addControl(new maplibregl.NavigationControl(), 'top-right');
  map.on('load', () => {
    map.addSource('listings', {
      type: 'geojson',
      data: geojson(),
      cluster: true,
      clusterMaxZoom: 14,
      clusterRadius: 40,
      promoteId: 'key',
    });
    map.addLayer({
      id: 'clusters',
      type: 'circle',
      source: 'listings',
      filter: ['has', 'point_count'],
      paint: {
        'circle-color': '#444',
        'circle-opacity': 0.8,
        'circle-radius': ['step', ['get', 'point_count'], 14, 20, 18, 100, 24],
        'circle-stroke-width': 2,
        'circle-stroke-color': '#fff',
      },
    });
    map.addLayer({
      id: 'cluster-count',
      type: 'symbol',
      source: 'listings',
      filter: ['has', 'point_count'],
      layout: { 'text-field': ['get', 'point_count_abbreviated'], 'text-font': ['Noto Sans Bold'], 'text-size': 12 },
      paint: { 'text-color': '#fff' },
    });
    map.addLayer({
      id: 'points',
      type: 'circle',
      source: 'listings',
      filter: ['!', ['has', 'point_count']],
      paint: {
        'circle-color': ['case', ['get', 'excluded'], '#999',
          ['match', ['get', 'source'], ...Object.entries(SOURCE_COLORS).flat(), '#666']],
        'circle-opacity': ['case', ['get', 'excluded'], 0.5, 1],
        'circle-radius': ['case', ['boolean', ['feature-state', 'hl'], false], 11, 7],
        'circle-stroke-width': ['case', ['get', 'new'], 3, 1.5],
        'circle-stroke-color': ['case', ['get', 'new'], '#f5b700', '#fff'],
      },
    });
    mapReady = true;
    updateMap();
  });

  map.on('click', 'clusters', async (e) => {
    const f = e.features[0];
    const zoom = await map.getSource('listings').getClusterExpansionZoom(f.properties.cluster_id);
    map.easeTo({ center: f.geometry.coordinates, zoom });
  });
  map.on('click', 'points', (e) => {
    const f = e.features[0];
    const l = listings.find((x) => keyOf(x) === f.properties.key);
    if (!l) return;
    new maplibregl.Popup({ maxWidth: '320px' })
      .setLngLat(f.geometry.coordinates)
      .setDOMContent(el('div', { className: 'popup' }, details(l)))
      .addTo(map);
    highlight(f.properties.key, true);
  });
  map.on('mouseenter', 'points', (e) => {
    map.getCanvas().style.cursor = 'pointer';
    highlight(e.features[0].properties.key, true);
  });
  map.on('mouseleave', 'points', () => {
    map.getCanvas().style.cursor = '';
  });
  for (const layer of ['clusters']) {
    map.on('mouseenter', layer, () => { map.getCanvas().style.cursor = 'pointer'; });
    map.on('mouseleave', layer, () => { map.getCanvas().style.cursor = ''; });
  }
}

// --- Status and refresh ----------------------------------------------------

function sourceText(s) {
  const name = SOURCE_LABELS[s.source] || s.source;
  let text = sourceStatusText(s, name);
  if (s.checks_blocked_until && new Date(s.checks_blocked_until) > new Date()) {
    text += ` (verifica annunci chiusi sospesa fino alle ${dateTime.format(new Date(s.checks_blocked_until))})`;
  }
  return text;
}

function sourceStatusText(s, name) {
  switch (s.status) {
    case 'ok': return `${name}: ok`;
    case 'blocked': return `${name}: bloccato, riprovo dopo le ${dateTime.format(new Date(s.blocked_until))}`;
    case 'error': return `${name}: errore`;
    default: return `${name}: mai scaricato`;
  }
}

async function loadStatus() {
  clearTimeout(statusTimer);
  let running = false;
  try {
    const resp = await fetch('/api/status');
    const st = await resp.json();
    running = st.running;
    const parts = [];
    if (running) parts.push('Aggiornamento in corso…');
    else if (st.last_run) parts.push(`Ultimo aggiornamento: ${dateTime.format(new Date(st.last_run.started))}`);
    else parts.push('Mai aggiornato.');
    if (!running && st.next_run) parts.push(`prossimo: ${dateTime.format(new Date(st.next_run))}`);
    statusLine.textContent = [parts.join(', '), ...st.sources.map(sourceText)].join(' · ');
    statusLine.title = st.sources.filter((s) => s.error).map((s) => `${s.source}: ${s.error}`).join('\n');
    refreshButton.disabled = running;
    if (wasRunning && !running) loadListings();
    // Pages arrive during a run: keep the list fresh.
    if (running) loadListings();
  } catch (err) {
    statusLine.textContent = `Stato non disponibile: ${err.message}`;
  }
  wasRunning = running;
  statusTimer = setTimeout(loadStatus, running ? 5000 : 60000);
}

refreshButton.addEventListener('click', async () => {
  refreshButton.disabled = true;
  try {
    const resp = await fetch('/api/refresh', { method: 'POST' });
    if (!resp.ok) throw new Error((await resp.json()).error || resp.statusText);
  } catch (err) {
    statusLine.textContent = `Impossibile aggiornare: ${err.message}`;
  }
  // Give the scheduler a moment to pick the trigger up.
  setTimeout(loadStatus, 500);
});

// --- Start -----------------------------------------------------------------

restoreFilters();
form.addEventListener('input', debounce(loadListings, 300));
form.addEventListener('reset', () => setTimeout(loadListings, 0));
form.addEventListener('submit', (e) => { e.preventDefault(); loadListings(); });
loadListings();
loadStatus();
initMap();
