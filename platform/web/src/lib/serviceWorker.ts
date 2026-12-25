/**
 * The service worker, served at /sw.js as the existing web's is
 * (apps/frontend/views/pwa_views.py), so a phone that has the existing one
 * updates to this in place and keeps its notifications.
 *
 * It keeps one page, /offline, and answers with it only a page the network
 * could not fetch. No page drawn for a reader, no answer from the gateway and
 * nothing of a session is ever stored.
 */
const WORKER = String.raw`
const CACHE = 'edify-offline-__VERSION__';
const OFFLINE = '/offline';

self.addEventListener('install', (event) => {
  self.skipWaiting();
  event.waitUntil(caches.open(CACHE).then((cache) => cache.add(new Request(OFFLINE, { cache: 'reload' }))));
});

// Every other cache goes, the existing web's included.
self.addEventListener('activate', (event) => {
  event.waitUntil(
    caches.keys()
      .then((names) => Promise.all(names.filter((name) => name !== CACHE).map((name) => caches.delete(name))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener('fetch', (event) => {
  if (event.request.method !== 'GET' || event.request.mode !== 'navigate') return;
  // Only a fetch that failed: a refusal or an error page is the app answering.
  event.respondWith(
    fetch(event.request).catch((error) => caches.match(OFFLINE, { cacheName: CACHE }).then((kept) => {
      if (!kept) throw error;
      return kept.text().then((html) => new Response(html.replace('data-offline-page>', 'data-offline-page data-navigation-failed>'),
        { headers: { 'Content-Type': 'text/html; charset=utf-8' } }));
    }))
  );
});

const windows = () => self.clients.matchAll({ type: 'window', includeUncontrolled: true });
const tellWindows = (message) => windows().then((open) => open.forEach((page) => page.postMessage(message)));

// The connection came back with no page in front: an open page sends.
self.addEventListener('sync', (event) => {
  if (event.tag === 'edify-outbox') event.waitUntil(tellWindows({ type: 'edify-outbox-replay' }));
});

// Phone notifications (internal/pushdelivery). Safari withdraws a
// subscription that shows nothing for a push, so there it always shows one.
const ALWAYS_SHOW = /Safari/.test(self.navigator.userAgent) && !/Chrome|Chromium|Android/.test(self.navigator.userAgent);
const ownPath = (url) => (typeof url === 'string' && url.startsWith('/') && !url.startsWith('//') ? url : '/notifications');

self.addEventListener('push', (event) => {
  let data = {};
  try { data = event.data ? event.data.json() : {}; } catch { data = {}; }
  const title = data.title || 'Edify';
  const url = ownPath(data.url);
  // The number on the app's icon, where the phone or computer draws one.
  if (typeof data.unread === 'number' && self.navigator.setAppBadge) self.navigator.setAppBadge(data.unread).catch(() => undefined);
  // A silent notification may not name a vibration (the browser refuses it).
  const felt = data.sound === false ? { silent: true } : data.vibrate === false ? { vibrate: [] } : {};
  event.waitUntil(windows().then((open) => {
    open.forEach((page) => page.postMessage({ type: 'edify-notification', id: data.id, title, body: data.body || '', url, shown: !page.focused || ALWAYS_SHOW }));
    if (!ALWAYS_SHOW && open.some((page) => page.focused)) return null;
    return self.registration.showNotification(title, {
      body: data.body || '', tag: data.tag || 'edify', renotify: true, icon: '/static/icons/icon-192.png', badge: '/static/icons/icon-maskable-192.png',
      timestamp: Date.parse(data.at) || Date.now(), requireInteraction: data.priority === 'urgent', data: { url, id: data.id }, ...felt,
    });
  }));
});

self.addEventListener('notificationclick', (event) => {
  event.notification.close();
  const url = self.location.origin + ownPath(event.notification.data && event.notification.data.url);
  event.waitUntil(windows().then((open) => {
    const page = open.find((client) => 'focus' in client);
    if (!page) return self.clients.openWindow(url);
    return page.focus().then((client) => (client && 'navigate' in client ? client.navigate(url) : self.clients.openWindow(url))).catch(() => self.clients.openWindow(url));
  }));
});

// A page says what is still unread: the rest was read elsewhere and leaves
// the phone's tray; at sign-out all of it does.
self.addEventListener('message', (event) => {
  const data = event.data || {};
  if (data.type !== 'edify-notifications-sync' || !self.registration.getNotifications) return;
  const unread = new Set((data.unread || []).map((id) => 'edify-' + id));
  if (self.navigator.setAppBadge && (data.clear || typeof data.count === 'number')) {
    (data.count && !data.clear ? self.navigator.setAppBadge(data.count) : self.navigator.clearAppBadge()).catch(() => undefined);
  }
  event.waitUntil(self.registration.getNotifications().then((shown) => shown.forEach((note) => {
    if (data.clear || (note.tag && note.tag.startsWith('edify-') && !unread.has(note.tag))) note.close();
  })));
});

self.addEventListener('pushsubscriptionchange', (event) => {
  event.waitUntil(tellWindows({ type: 'edify-push-resubscribe' }));
});
`;

/** The worker for one build of the offline page: a changed page is a changed worker, which fetches it afresh. */
export function serviceWorker(version: string): string {
  return WORKER.replace('__VERSION__', version);
}
