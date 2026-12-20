(() => {
  'use strict';
  const section = document.querySelector('[data-members]');
  if (!section) return;
  const form = section.querySelector('[data-members-form]');
  const result = section.querySelector('[data-members-result]');
  const csrf = section.querySelector('[data-members-csrf]').value;
  const endpoint = section.dataset.members;
  let revision = 0;
  const put = (parent, tag, value) => { const el = document.createElement(tag); el.textContent = value; parent.append(el); return el; };
  const button = (parent, label) => { const el = put(parent, 'button', label); el.type = 'button'; el.className = 'btn'; return el; };
  async function search(page) {
    const requestRevision = ++revision;
    const params = new URLSearchParams(new FormData(form)); params.set('page', String(page));
    result.textContent = 'Wyszukiwanie…';
    try {
      const response = await fetch(endpoint + '?' + params, {headers: {'Accept': 'application/json'}});
      if (!response.ok) throw new Error();
      const data = await response.json();
      if (requestRevision !== revision) return;
      result.replaceChildren();
      put(result, 'p', `Wyniki: ${data.total}. Strona ${data.page} z ${data.pages || 1}.`);
      if (!data.members.length) { put(result, 'p', 'Nie znaleziono mieszkańców.'); return; }
      const states = {pending:'Oczekuje', approved:'Zatwierdzone', rejected:'Odrzucone', blocked:'Zablokowane'};
      data.members.forEach(member => {
        const card = document.createElement('article'); card.className = 'card stack';
        put(card, 'h3', member.name); put(card, 'p', `${member.email} · lokal ${member.unit} · ${member.role_label} · ${states[member.status] || member.status}${member.is_admin ? ' · administrator' : ''}`);
        if (member.reject_reason) put(card, 'p', 'Powód: ' + member.reject_reason);
        if (member.status === 'blocked') {
          const action = document.createElement('form'); action.method = 'post'; action.action = endpoint + '/' + encodeURIComponent(member.id);
          const hidden = (name, value) => { const input = document.createElement('input'); input.type = 'hidden'; input.name = name; input.value = value; action.append(input); };
          hidden('_csrf', csrf); hidden('decision', 'unblock');
          const submit = document.createElement('button'); submit.className = 'btn'; submit.type = 'submit'; submit.textContent = 'Sprawdź skutki odblokowania'; action.append(submit); card.append(action);
        }
        result.append(card);
      });
      const nav = document.createElement('nav'); nav.className = 'row'; nav.setAttribute('aria-label', 'Strony mieszkańców'); result.append(nav);
      if (data.page > 1) button(nav, 'Poprzednia strona mieszkańców').addEventListener('click', () => search(data.page - 1));
      if (data.page < data.pages) button(nav, 'Następna strona mieszkańców').addEventListener('click', () => search(data.page + 1));
    } catch (_) { if (requestRevision === revision) result.textContent = 'Nie udało się pobrać mieszkańców. Spróbuj ponownie.'; }
  }
  form.hidden = false;
  const invalidate = () => { revision++; result.replaceChildren(); };
  form.addEventListener('input', invalidate); form.addEventListener('change', invalidate);
  form.addEventListener('submit', event => { event.preventDefault(); search(1); });
})();
