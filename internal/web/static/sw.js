// Service worker Domofonu: nie buforuje danych. Przy braku sieci pokazuje wyłącznie ogólny komunikat.
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', e => e.waitUntil(self.clients.claim()));

self.addEventListener('fetch', event => {
  if (event.request.mode !== 'navigate') return;
  event.respondWith(fetch(event.request).catch(() => new Response(
    '<!doctype html><html lang="pl"><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Brak połączenia – Domofon</title><main><h1>Brak połączenia</h1><p>Sprawdź połączenie z internetem i odśwież stronę.</p></main></html>',
    {status: 503, headers: {'Content-Type': 'text/html; charset=utf-8', 'Cache-Control': 'no-store'}}
  )));
});

self.addEventListener('push', event => {
  let d = {};
  try { d = event.data ? event.data.json() : {}; } catch (_) { /* tekst bez struktury */ }
  const title = d.title || 'Domofon';
  event.waitUntil(self.registration.showNotification(title, {
    body: d.body || 'Nowe powiadomienie w Domofonie',
    tag: d.tag || undefined,
    icon: '/static/icon.svg',
    data: { url: d.url || '/' },
  }));
});

self.addEventListener('notificationclick', event => {
  event.notification.close();
  let target; try { target = new URL((event.notification.data && event.notification.data.url) || '/', self.location.origin); } catch (_) { target = new URL('/', self.location.origin); }
  const url = target.origin === self.location.origin ? target.href : self.location.origin + '/';
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(list => {
    for (const c of list) {
      if (c.url === url && 'focus' in c) return c.focus();
    }
    return self.clients.openWindow(url);
  }));
});
