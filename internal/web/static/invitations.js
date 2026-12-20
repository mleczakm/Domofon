(() => {
  'use strict';
  const section = document.querySelector('[data-invites]');
  if (!section) return;
  const form = section.querySelector('[data-invite-form]');
  const result = section.querySelector('[data-invite-result]');
  const listButton = section.querySelector('[data-invite-list]');
  const items = section.querySelector('[data-invite-items]');
  const endpoint = section.dataset.invites;
  const put = (parent, tag, value) => { const el = document.createElement(tag); el.textContent = value; parent.append(el); return el; };
  const request = async (url, options = {}) => {
    const response = await fetch(url, {headers: {'Accept': 'application/json'}, ...options});
    const data = await response.json();
    if (!response.ok) throw new Error(data.message || 'Nie udało się wykonać operacji.');
    return data;
  };
  form.hidden = false; listButton.hidden = false;
  form.addEventListener('submit', async event => {
    event.preventDefault();
    const button = form.querySelector('button'); button.disabled = true;
    result.textContent = 'Tworzenie zaproszenia…';
    try {
      const body = new FormData(form);
      const posterAllowed = !String(body.get('email') || '').trim() && !String(body.get('unit') || '').trim();
      const data = await request(endpoint, {method: 'POST', body});
      result.replaceChildren();
      put(result, 'p', 'Zaproszenie utworzone. Skopiuj link teraz — nie będzie ponownie dostępny.');
      const input = document.createElement('input'); input.type = 'text'; input.readOnly = true; input.value = data.url; input.setAttribute('aria-label', 'Link zaproszenia'); result.append(input);
      put(result, 'p', 'Ważne do: ' + new Date(data.expires_at).toLocaleString('pl-PL', {timeZone: 'Europe/Warsaw'}));
      if (posterAllowed) {
        try {
          const qr = qrcode(0, 'M'); qr.addData(data.url); qr.make();
          const modules = qr.getModuleCount(); const quiet = 4;
          const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg');
          svg.setAttribute('viewBox', `0 0 ${modules + quiet * 2} ${modules + quiet * 2}`);
          svg.setAttribute('role', 'img'); svg.setAttribute('aria-label', 'Kod QR do rejestracji');
          svg.setAttribute('class', 'invitation-qr');
          const background = document.createElementNS(svg.namespaceURI, 'rect');
          background.setAttribute('width', '100%'); background.setAttribute('height', '100%'); background.setAttribute('fill', '#fff'); svg.append(background);
          let path = '';
          for (let y = 0; y < modules; y++) for (let x = 0; x < modules; x++) if (qr.isDark(y, x)) path += `M${x + quiet},${y + quiet}h1v1h-1z`;
          const pixels = document.createElementNS(svg.namespaceURI, 'path'); pixels.setAttribute('d', path); pixels.setAttribute('fill', '#000'); svg.append(pixels);
          const preview = document.createElement('div'); preview.className = 'invitation-qr-preview'; preview.append(svg); result.append(preview);
          const print = put(result, 'button', 'Drukuj plakat zaproszenia'); print.type = 'button'; print.className = 'btn';
          print.addEventListener('click', () => {
            const poster = document.createElement('section'); poster.className = 'invitation-poster-print';
            put(poster, 'h1', 'Dołącz do Domofonu');
            put(poster, 'p', section.dataset.community);
            poster.append(svg.cloneNode(true));
            put(poster, 'p', 'Zeskanuj kod lub wpisz adres:');
            put(poster, 'p', data.url).className = 'invitation-print-url';
            put(poster, 'p', 'Po rejestracji dostęp do wspólnoty zatwierdza administrator.');
            put(poster, 'p', 'Zaproszenie jest ważne do ' + new Date(data.expires_at).toLocaleDateString('pl-PL', {timeZone: 'Europe/Warsaw'}) + '.');
            document.body.append(poster); document.body.classList.add('invitation-printing');
            const cleanup = () => { document.body.classList.remove('invitation-printing'); poster.remove(); };
            window.addEventListener('afterprint', cleanup, {once: true});
            try { window.print(); } catch (_) { window.removeEventListener('afterprint', cleanup); cleanup(); }
          });
        } catch (_) { put(result, 'p', 'Nie udało się przygotować kodu QR. Nadal możesz skopiować link.'); }
      }

    } catch (error) { result.textContent = error.message; }
    finally { button.disabled = false; }
  });
  listButton.addEventListener('click', async () => {
    listButton.disabled = true; items.textContent = 'Ładowanie…';
    try {
      const data = await request(endpoint);
      items.replaceChildren();
      if (!data.invitations.length) put(items, 'p', 'Brak zaproszeń.');
      const states = {active:'aktywne', expired:'wygasłe', revoked:'unieważnione', used:'wykorzystane'};
      data.invitations.forEach(invite => {
        const card = document.createElement('div'); card.className = 'stack';
        put(card, 'p', `#${invite.id} · ${states[invite.state] || invite.state} · użycia ${invite.uses}/${invite.max_uses}${invite.email ? ' · ' + invite.email : ''}${invite.unit ? ' · lokal ' + invite.unit : ''}`);
        if (invite.state === 'active') {
          const button = put(card, 'button', 'Unieważnij zaproszenie'); button.type = 'button'; button.className = 'btn';
          button.addEventListener('click', () => {
            button.hidden = true;
            const prompt = put(card, 'p', 'Link przestanie działać. Osoby, które już dołączyły, zachowają członkostwo.');
            const confirm = put(card, 'button', 'Potwierdź unieważnienie'); confirm.type = 'button'; confirm.className = 'btn danger';
            const cancel = put(card, 'button', 'Anuluj'); cancel.type = 'button'; cancel.className = 'btn';
            cancel.addEventListener('click', () => { prompt.remove(); confirm.remove(); cancel.remove(); button.hidden = false; });
            confirm.addEventListener('click', async () => {
              confirm.disabled = true;
              try {
                const body = new FormData(); body.set('_csrf', form.querySelector('[name=_csrf]').value); body.set('confirm', '1');
                await request(`${endpoint}/${invite.id}/uniewaznij`, {method: 'POST', body});
                listButton.click();
              } catch (error) { prompt.textContent = error.message; confirm.disabled = false; }
            });
          });
        }
        items.append(card);
      });
    } catch (error) { items.textContent = error.message; }
    finally { listButton.disabled = false; }
  });
})();
