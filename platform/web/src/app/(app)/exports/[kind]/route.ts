import { cookies } from 'next/headers';
import { NextResponse } from 'next/server';

import { environment } from '@/lib/environment';
import { ACCESS_COOKIE } from '@/lib/session';

const ALLOWED_KINDS = new Set([
  'school_directory',
  'country_map_schools',
  'core_schools',
  'clusters',
  'cluster_schools',
  'completed_visits',
  'finance_weekly',
  'ssa_records',
  'escalations',
  'leave_requests',
  'debriefs',
  'decision_log',
]);

const ALLOWED_FILTER_KEYS = new Set([
  'fy', 'district', 'sub_county', 'school_type', 'cluster_status', 'project_status', 'gap', 'tab', 'q', 'cluster_id',
]);
const ALLOWED_FORMATS = new Set(['csv', 'xlsx', 'pdf']);

/**
 * Streams a native Go CSV, XLSX, or PDF export directly to the browser without
 * calling Django, preserving authorized query filters (FY, district, type,
 * search, cluster) and requested output format (?format=csv|xlsx|pdf).
 */
export async function GET(request: Request, context: { params: Promise<{ kind: string }> }) {
  const { kind } = await context.params;
  if (!ALLOWED_KINDS.has(kind)) {
    return NextResponse.json({ error: 'Unsupported export kind.' }, { status: 400 });
  }
  const token = (await cookies()).get(ACCESS_COOKIE)?.value;
  if (!token) {
    return NextResponse.json({ error: 'Sign in first.' }, { status: 401 });
  }
  const url = new URL(request.url);
  const rawFormat = (url.searchParams.get('format') || 'csv').trim().toLowerCase();
  const format = rawFormat === 'excel' ? 'xlsx' : rawFormat;
  if (!ALLOWED_FORMATS.has(format)) {
    return NextResponse.json({ error: 'Unsupported export format. Use csv, xlsx, or pdf.' }, { status: 400 });
  }
  const filters: Record<string, string> = {};
  for (const [k, v] of url.searchParams.entries()) {
    if (ALLOWED_FILTER_KEYS.has(k.toLowerCase()) && v.trim()) {
      filters[k.toLowerCase()] = v.trim();
    }
  }

  const gatewayUrl = environment().gatewayUrl;
  const fileRes = await fetch(`${gatewayUrl}/api/v1/exports`, {
    method: 'POST',
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
    },
    body: JSON.stringify({ kind, format, filters, inline: true }),
    cache: 'no-store',
  });
  if (!fileRes.ok) {
    const body = await fileRes.text();
    return new NextResponse(body || 'Could not generate export.', {
      status: fileRes.status,
      headers: { 'Content-Type': fileRes.headers.get('Content-Type') ?? 'application/json' },
    });
  }
  const payload = await fileRes.arrayBuffer();
  return new NextResponse(payload, {
    status: 200,
    headers: {
      'Content-Type': fileRes.headers.get('Content-Type') ?? 'application/octet-stream',
      'Content-Disposition': fileRes.headers.get('Content-Disposition') ?? `attachment; filename="${kind}.${format}"`,
      'Cache-Control': 'no-store',
    },
  });
}
