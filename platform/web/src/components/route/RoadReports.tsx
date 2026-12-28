'use client';

/**
 * Road condition reports: filing one, and the list of the open ones, where a
 * reviewer confirms a report or clears it once the road is open. The gateway
 * decides who reviews (routeplan.MayReview).
 */
import { useState } from 'react';

import { usualImpact } from '@/lib/routePlanner';
import type { LatLngPoint, RoadConditionReportData } from '@/lib/routePlanner';
import { smartApi } from '@/lib/smartRouteApi';
import { reportedAt } from '@/lib/routeView';

export function RoadConditionModal({
  defaultPoint,
  onClose,
  onCreated,
}: {
  defaultPoint: LatLngPoint;
  onClose: () => void;
  onCreated: (report: RoadConditionReportData) => void;
}) {
  const [roadName, setRoadName] = useState('');
  const [category, setCategory] = useState('road_closed');
  const [impact, setImpact] = useState<string>(usualImpact('road_closed'));
  const [notes, setNotes] = useState('');
  const [lat, setLat] = useState(defaultPoint.lat.toFixed(5));
  const [lng, setLng] = useState(defaultPoint.lng.toFixed(5));
  const [submitting, setSubmitting] = useState(false);
  const [err, setErr] = useState('');

  const submit = async (e: React.FormEvent) => {
    e.preventDefault();
    setSubmitting(true);
    setErr('');
    try {
      const res = await smartApi<{ report: RoadConditionReportData }>('smart-route/road-conditions', {
        method: 'POST',
        body: JSON.stringify({
          road_name: roadName,
          category,
          impact_level: impact,
          notes,
          lat: Number(lat),
          lng: Number(lng),
          radius_meters: 1500,
          expires_hours: 72,
        }),
      });
      onCreated(res.report);
    } catch (error) {
      setErr(error instanceof Error ? error.message : 'Could not save road condition report.');
    } finally {
      setSubmitting(false);
    }
  };

  return (
    <div className="fixed inset-0 z-50 grid place-items-center bg-slate-900/50 p-4" role="dialog" aria-modal="true" aria-label="Report road condition">
      <form onSubmit={submit} className="w-full max-w-md space-y-3.5 rounded-[16px] bg-white p-5 shadow-2xl">
        <div className="flex items-center justify-between">
          <h2 className="text-[17px] font-bold text-[#0f172a]">Report Road Condition</h2>
          <button type="button" onClick={onClose} className="text-slate-500 hover:text-slate-800" aria-label="Close modal">
            ✕
          </button>
        </div>
        <p className="text-[12px] text-slate-600">
          Staff reports are recorded as <strong>Unverified</strong> until reviewed by an authorized supervisor and warn field staff near this road segment.
        </p>
        <label className="block text-[12px] font-semibold text-slate-700">
          Road / Bridge / Segment Name *
          <input
            type="text"
            required
            value={roadName}
            onChange={(e) => setRoadName(e.target.value)}
            placeholder="e.g., Sezibwa Bridge, Mukono–Kayunga Rd"
            className="mt-1 h-9 w-full rounded-[8px] border border-[var(--edify-border)] px-3 text-[13px]"
          />
        </label>
        <div className="grid grid-cols-2 gap-2.5">
          <label className="block text-[12px] font-semibold text-slate-700">
            Condition Category
            <select value={category} onChange={(e) => { setCategory(e.target.value); setImpact(usualImpact(e.target.value)); }} className="mt-1 h-9 w-full rounded-[8px] border border-[var(--edify-border)] px-2 text-[13px]">
              <option value="road_closed">Road closed</option>
              <option value="road_flooded">Road flooded</option>
              <option value="bridge_damaged">Bridge damaged</option>
              <option value="under_construction">Under construction</option>
              <option value="poor_condition">Poor road condition</option>
              <option value="severe_congestion">Severe congestion</option>
              <option value="road_reopened">Road reopened</option>
            </select>
          </label>
          <label className="block text-[12px] font-semibold text-slate-700">
            Travel Impact
            <select value={impact} onChange={(e) => setImpact(e.target.value)} className="mt-1 h-9 w-full rounded-[8px] border border-[var(--edify-border)] px-2 text-[13px]">
              <option value="impassable">Impassable</option>
              <option value="delay">Major delay</option>
              <option value="advisory">Advisory</option>
            </select>
          </label>
        </div>
        <div className="grid grid-cols-2 gap-2.5">
          <label className="block text-[12px] font-semibold text-slate-700">
            Latitude
            <input type="text" value={lat} onChange={(e) => setLat(e.target.value)} className="mt-1 h-9 w-full rounded-[8px] border border-[var(--edify-border)] px-3 text-[13px]" />
          </label>
          <label className="block text-[12px] font-semibold text-slate-700">
            Longitude
            <input type="text" value={lng} onChange={(e) => setLng(e.target.value)} className="mt-1 h-9 w-full rounded-[8px] border border-[var(--edify-border)] px-3 text-[13px]" />
          </label>
        </div>
        <label className="block text-[12px] font-semibold text-slate-700">
          Field Notes
          <textarea
            rows={2}
            value={notes}
            onChange={(e) => setNotes(e.target.value)}
            placeholder="Describe detour or safety guidance…"
            className="mt-1 w-full rounded-[8px] border border-[var(--edify-border)] p-2.5 text-[13px]"
          />
        </label>
        {err ? <p className="text-[12px] font-semibold text-red-700">{err}</p> : null}
        <div className="flex justify-end gap-2 pt-1">
          <button type="button" onClick={onClose} className="h-9 rounded-[8px] border border-[var(--edify-border)] px-4 text-[13px] font-semibold text-slate-700">
            Cancel
          </button>
          <button type="submit" disabled={submitting} className="h-9 rounded-[8px] bg-[var(--brand-primary)] px-4 text-[13px] font-semibold text-white">
            {submitting ? 'Submitting…' : 'Submit Report'}
          </button>
        </div>
      </form>
    </div>
  );
}

const IMPACT_WORDS: Record<string, string> = { impassable: 'Impassable', delay: 'Major delay', advisory: 'Advisory' };

export function RoadReportsModal({
  reports,
  mayReview,
  onClose,
  onReviewed,
}: {
  reports: readonly RoadConditionReportData[];
  mayReview: boolean;
  onClose: () => void;
  onReviewed: (id: string, status: 'verified' | 'resolved', roadName: string) => void;
}) {
  const [busyId, setBusyId] = useState('');
  const [err, setErr] = useState('');

  const review = async (report: RoadConditionReportData, status: 'verified' | 'resolved') => {
    setBusyId(report.id);
    setErr('');
    try {
      await smartApi(`smart-route/road-conditions/${encodeURIComponent(report.id)}/verify`, { method: 'POST', body: JSON.stringify({ status }) });
      onReviewed(report.id, status, report.road_name);
    } catch (error) {
      setErr(error instanceof Error ? error.message : 'The report could not be updated. Please try again.');
    } finally {
      setBusyId('');
    }
  };

  return (
    <div className="fixed inset-0 z-50 grid place-items-center bg-slate-900/50 p-4" role="dialog" aria-modal="true" aria-label="Open road reports">
      <div className="flex max-h-[86vh] w-full max-w-lg flex-col rounded-[16px] bg-white p-5 shadow-2xl">
        <div className="flex items-center justify-between">
          <h2 className="text-[17px] font-bold text-[#0f172a]">Open Road Reports</h2>
          <button type="button" onClick={onClose} className="text-slate-500 hover:text-slate-800" aria-label="Close road reports">
            ✕
          </button>
        </div>
        <p className="mt-1 text-[12px] text-slate-600">
          {mayReview ? 'Confirm a report you have checked, or clear it once the road is open.' : 'A Program Lead or Country Director confirms these reports and clears them once the road is open.'}
        </p>
        {err ? <p className="mt-2 text-[12px] font-semibold text-red-700" role="alert">{err}</p> : null}
        {reports.length === 0 ? <p className="py-6 text-center text-[13px] text-slate-600">No road reports are open.</p> : null}
        <ul className="mt-3 space-y-2 overflow-y-auto">
          {reports.map((report) => (
            <li key={report.id} className="rounded-[10px] border border-[var(--edify-border)] p-3 text-[13px]" data-road-report={report.id}>
              <p className="font-semibold text-slate-900">{report.road_name}</p>
              <p className="text-[12px] text-slate-600">
                {report.category.replaceAll('_', ' ')} · {IMPACT_WORDS[report.impact_level] ?? report.impact_level} · {report.verification_status}
              </p>
              <p className="text-[12px] text-slate-600">
                Reported{report.reported_by_name ? ` by ${report.reported_by_name}` : ''} {reportedAt(report.reported_at)}. Ends {reportedAt(report.expires_at)}.
              </p>
              {report.notes ? <p className="mt-1 text-[12px] text-slate-700">{report.notes}</p> : null}
              {mayReview ? (
                <div className="mt-2 flex gap-2">
                  {report.verification_status === 'verified' ? null : (
                    <button type="button" disabled={busyId !== ''} onClick={() => void review(report, 'verified')} className="h-8 rounded-[8px] bg-[var(--brand-primary)] px-3 text-[12px] font-semibold text-white disabled:opacity-60">
                      Confirm Report
                    </button>
                  )}
                  <button type="button" disabled={busyId !== ''} onClick={() => void review(report, 'resolved')} className="h-8 rounded-[8px] border border-[var(--edify-border)] px-3 text-[12px] font-semibold text-slate-700 disabled:opacity-60">
                    Road Is Open
                  </button>
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      </div>
    </div>
  );
}
