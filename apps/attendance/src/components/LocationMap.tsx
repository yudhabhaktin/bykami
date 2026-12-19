import { useEffect, useRef, useState, type FormEvent } from "react";
import { Map as MlMap, Marker, NavigationControl, setWorkerUrl } from "maplibre-gl";
import workerUrl from "maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url";
import "maplibre-gl/dist/maplibre-gl.css";

// MapLibre parses tiles in a worker. Vite emits that worker as its own asset,
// so MapLibre is pointed at it and the CSP only needs worker-src 'self'.
setWorkerUrl(workerUrl);

const STYLE_URL = "https://tiles.openfreemap.org/styles/liberty";
const SEARCH_URL = "https://nominatim.openstreetmap.org/search";
// Initial view when no coordinates are set yet: Indonesia.
const DEFAULT_CENTER: [number, number] = [118, -2.5];
const DEFAULT_ZOOM = 4.3;
const PICK_ZOOM = 16;

interface Props {
  latitude: string;
  longitude: string;
  onPick: (lat: number, lng: number) => void;
}

interface Place {
  place_id: number;
  display_name: string;
  lat: string;
  lon: string;
}

function parseCoords(lat: string, lng: string): [number, number] | null {
  if (lat.trim() === "" || lng.trim() === "") return null;
  const a = Number(lat);
  const b = Number(lng);
  if (Number.isNaN(a) || Number.isNaN(b) || a < -90 || a > 90 || b < -180 || b > 180) return null;
  return [a, b];
}

function shortName(displayName: string): string {
  return displayName.split(",")[0]?.trim() || displayName;
}

/**
 * Outlet location picker: a MapLibre map with a draggable pin plus an explicit
 * place-name search (OpenStreetMap Nominatim, requested only on submit). The
 * latitude/longitude text inputs remain the source of truth; the map follows
 * them and writes back rounded coordinates when the pin is clicked or dragged.
 */
export function LocationMap({ latitude, longitude, onPick }: Props) {
  const containerRef = useRef<HTMLDivElement | null>(null);
  const mapRef = useRef<MlMap | null>(null);
  const markerRef = useRef<Marker | null>(null);
  const placeRef = useRef<((lat: number, lng: number) => void) | null>(null);
  const onPickRef = useRef(onPick);
  onPickRef.current = onPick;

  const [query, setQuery] = useState("");
  const [results, setResults] = useState<Place[]>([]);
  const [searching, setSearching] = useState(false);
  const [searchMsg, setSearchMsg] = useState<string | null>(null);

  useEffect(() => {
    const container = containerRef.current;
    if (!container) return;
    const initial = parseCoords(latitude, longitude);
    const map = new MlMap({
      container,
      style: STYLE_URL,
      center: initial ? [initial[1], initial[0]] : DEFAULT_CENTER,
      zoom: initial ? PICK_ZOOM : DEFAULT_ZOOM,
      attributionControl: { compact: true },
    });
    map.addControl(new NavigationControl({ showCompass: false }), "top-right");
    mapRef.current = map;

    const place = (lat: number, lng: number) => {
      if (!markerRef.current) {
        const marker = new Marker({ draggable: true }).setLngLat([lng, lat]).addTo(map);
        marker.on("dragend", () => {
          const p = marker.getLngLat();
          onPickRef.current(p.lat, p.lng);
        });
        markerRef.current = marker;
      } else {
        markerRef.current.setLngLat([lng, lat]);
      }
    };
    placeRef.current = place;
    if (initial) place(initial[0], initial[1]);
    map.on("click", (e) => {
      place(e.lngLat.lat, e.lngLat.lng);
      onPickRef.current(e.lngLat.lat, e.lngLat.lng);
    });

    return () => {
      markerRef.current = null;
      placeRef.current = null;
      map.remove();
      mapRef.current = null;
    };
    // The map is created once; later coordinate changes are handled below.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  // Coordinates changed by typing or by choosing a search result move the pin
  // and pan the map. A pin drag/click already moved the marker, so the
  // epsilon check makes this a no-op for the round-trip through the inputs.
  useEffect(() => {
    const map = mapRef.current;
    if (!map) return;
    const c = parseCoords(latitude, longitude);
    if (!c) return;
    const cur = markerRef.current?.getLngLat();
    if (cur && Math.abs(cur.lat - c[0]) < 1e-7 && Math.abs(cur.lng - c[1]) < 1e-7) return;
    placeRef.current?.(c[0], c[1]);
    map.jumpTo({ center: [c[1], c[0]], zoom: Math.max(map.getZoom(), 15) });
  }, [latitude, longitude]);

  const search = async (e: FormEvent) => {
    e.preventDefault();
    const q = query.trim();
    if (q.length < 3) {
      setSearchMsg("Ketik minimal 3 karakter nama tempat atau alamat.");
      return;
    }
    setSearching(true);
    setSearchMsg(null);
    setResults([]);
    try {
      const url = `${SEARCH_URL}?format=jsonv2&limit=5&accept-language=id&q=${encodeURIComponent(q)}`;
      const res = await fetch(url, { headers: { Accept: "application/json" } });
      if (!res.ok) throw new Error(`HTTP ${res.status}`);
      const data = (await res.json()) as Place[];
      if (!Array.isArray(data) || data.length === 0) {
        setSearchMsg("Lokasi tidak ditemukan. Geser pin di peta secara manual.");
      } else {
        setResults(data);
      }
    } catch {
      setSearchMsg("Pencarian gagal (periksa koneksi). Pin tetap bisa digeser manual di peta.");
    } finally {
      setSearching(false);
    }
  };

  const choose = (p: Place) => {
    const lat = Number(p.lat);
    const lng = Number(p.lon);
    if (Number.isNaN(lat) || Number.isNaN(lng)) return;
    onPick(lat, lng);
    setResults([]);
    setQuery(shortName(p.display_name));
    setSearchMsg(null);
  };

  return (
    <div className="map-picker">
      <form className="map-search" onSubmit={(e) => void search(e)}>
        <input
          type="search"
          value={query}
          onChange={(e) => setQuery(e.target.value)}
          placeholder="Cari nama tempat / alamat…"
          aria-label="Cari lokasi outlet"
        />
        <button type="submit" className="btn small-btn" disabled={searching}>
          {searching ? "Mencari…" : "Cari"}
        </button>
      </form>
      {searchMsg && <p className="hint small">{searchMsg}</p>}
      {results.length > 0 && (
        <ul className="map-results">
          {results.map((p) => (
            <li key={p.place_id}>
              <button type="button" className="map-result" onClick={() => choose(p)}>
                {p.display_name}
              </button>
            </li>
          ))}
        </ul>
      )}
      <div ref={containerRef} className="map-canvas" />
      <p className="hint small">
        Klik peta atau geser pin untuk menandai lokasi outlet. Koordinat di atas tetap bisa diketik manual. Peta:
        OpenFreeMap / OpenStreetMap.
      </p>
    </div>
  );
}
