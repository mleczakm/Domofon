// Service worker Domofonu: tylko powiadomienia push. Nie przechwytuje żądań ani niczego nie buforuje,
// więc nie może pokazać nieaktualnych ani cudzych danych.
self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', e => e.waitUntil(self.clients.claim()));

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
  const url = new URL((event.notification.data && event.notification.data.url) || '/', self.location.origin).href;
  event.waitUntil(self.clients.matchAll({ type: 'window', includeUncontrolled: true }).then(list => {
    for (const c of list) {
      if (c.url === url && 'focus' in c) return c.focus();
    }
    return self.clients.openWindow(url);
  }));
});
