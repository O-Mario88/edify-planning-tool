/*
 * Verify Location (Smart Route brief, parts 2 and 11) in the app: the words
 * and checks the report form and the review queue share (as the web's
 * lib/locationReport). The gateway checks everything
 * again; these only spare the person a round trip.
 */
import { home } from '../../config/homeCountry';
import type { LocationReport } from '../../gen/edify/routes/v1/routes_pb';
import { inCountry } from '../../offline/gpsMath';

export type ReportKind = 'wrong' | 'missing';

/** A school with no usable point is reported missing; one with a point, wrong. */
export function kindFor(locationStatus: string): ReportKind {
  return locationStatus === 'verified' || locationStatus === 'recorded' ? 'wrong' : 'missing';
}

export interface TypedPoint {
  readonly lat: number;
  readonly lng: number;
}

/** A point in the country, as somebody would type it. */
export function examplePoint(): [string, string] {
  const { minLat, maxLat, minLng, maxLng } = home().bounds;
  return home().code === 'UG' ? ['0.347600', '32.582500'] : [((minLat + maxLat) / 2).toFixed(6), ((minLng + maxLng) / 2).toFixed(6)];
}

/** A typed latitude and longitude, or why they will not do. */
export function parsePoint(latText: string, lngText: string): TypedPoint | string {
  const lat = Number(latText.trim());
  const lng = Number(lngText.trim());
  if (latText.trim() === '' || lngText.trim() === '' || Number.isNaN(lat) || Number.isNaN(lng)) {
    return `Type the latitude and longitude as numbers, like ${examplePoint().join(' and ')}.`;
  }
  if (!inCountry(lat, lng)) {
    return `That point is not in ${home().name}. Check the latitude and longitude.`;
  }
  return { lat, lng };
}

/** "0.402100, 32.640200". */
export function pointText(point: { lat: number; lng: number } | undefined): string {
  return point ? `${point.lat.toFixed(6)}, ${point.lng.toFixed(6)}` : 'No point given';
}

/** How far the proposed point is from the one shown, in words. */
export function movedText(report: Pick<LocationReport, 'previous' | 'proposed' | 'movedMeters'>): string {
  if (!report.proposed) return 'No new point proposed';
  if (!report.previous) return 'No usable point was on record';
  const m = Number(report.movedMeters);
  return m < 1000 ? `${m} m from the point on record (straight line)` : `${(m / 1000).toFixed(1)} km from the point on record (straight line)`;
}

/** "Device location, accurate to 12 m" and the like. */
export function sourceText(report: Pick<LocationReport, 'pointSource' | 'accuracyM'>): string {
  if (report.pointSource === 'device') return `Device location, accurate to ${Math.round(report.accuracyM)} m`;
  if (report.pointSource === 'typed') return 'Typed in';
  return 'No point given';
}

const dateOf = (stamp: string) => new Intl.DateTimeFormat('en-GB', { day: '2-digit', month: 'short', year: 'numeric', timeZone: home().timeZone }).format(new Date(stamp));

/** "Paul N. on 14 Nov 2026". */
export function reportedText(report: Pick<LocationReport, 'reportedByName' | 'reportedAt'>): string {
  const when = report.reportedAt ? dateOf(report.reportedAt) : '';
  return [report.reportedByName || 'Someone', when ? `on ${when}` : ''].filter(Boolean).join(' ');
}

/** A key for one report, so a retried send never files a second. */
export function reportKey(): string {
  return `${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 12)}`;
}

/** The longest a device may wait for a fix. */
export const LOCATE_TIMEOUT_MS = 20_000;
/** A device reading coarser than this is refused, as the gateway refuses it. */
export const DEVICE_ACCURACY_MAX_M = 200;
