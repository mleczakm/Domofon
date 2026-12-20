(() => {
  'use strict';
  const section = document.querySelector('[data-tenant-change]');
  if (!section) return;
  const form = section.querySelector('[data-tenant-form]');
  const result = section.querySelector('[data-tenant-result]');
  const put = (parent, tag, value) => { const el = document.createElement(tag); el.textContent = value; parent.append(el); return el; };
  section.hidden = false; // bez JavaScript zmiana najemcy nie jest dostępna: wymaga podglądu i potwierdzenia
  const send = async extra => {
    const unit = form.elements.unit.value.trim();
    const body = new URLSearchParams({_csrf: form.elements._csrf.value, invite_email: form.elements.invite_email.value.trim(), ...extra});
    const response = await fetch(section.dataset.tenantChange + encodeURIComponent(unit) + '/najemca', {method: 'POST', headers: {'Accept': 'application/json'}, body});
    return {response, data: await response.json().catch(() => ({}))};
  };
  let version = 0;
  form.addEventListener('input', () => { version++; result.replaceChildren(); });
  const showPreview = data => {
    result.replaceChildren();
    if (data.error === 'preview_changed') put(result, 'p', 'Lista osób w lokalu zmieniła się od poprzedniego podglądu. Sprawdź ją jeszcze raz.');
    (data.consequences || []).forEach(line => put(result, 'p', line));
    const names = (title, list) => { if (list && list.length) { put(result, 'h3', title); const ul = put(result, 'ul', ''); list.forEach(x => put(ul, 'li', `${x.name} (${x.status})`)); } };
    names('Stracą dostęp', data.leaving); names('Zostają', data.staying);
    const go = put(result, 'button', 'Potwierdzam zmianę najemcy'); go.type = 'button'; go.className = 'btn danger';
    const mine = version;
    go.addEventListener('click', async () => {
      go.disabled = true;
      try {
        const {response, data: out} = await send({confirm: '1', token: data.token});
        if (mine !== version) return;
        if (response.ok) result.textContent = `Zapisano. Dostęp straciło: ${out.removed}.${out.invitation_id ? ' Nowy najemca dostał zaproszenie.' : ''}`;
        else if (response.status === 409 && out.token) showPreview(out);
        else { result.textContent = out.message || 'Nie udało się zapisać zmiany.'; go.disabled = false; }
      } catch (_) { result.textContent = 'Nie udało się zapisać zmiany. Sprawdź stan lokalu przed ponowną próbą.'; }
    });
  };
  form.addEventListener('submit', async event => {
    event.preventDefault();
    result.textContent = 'Sprawdzanie lokalu…';
    try {
      const {response, data} = await send({});
      if (response.status === 409 && data.token) showPreview(data);
      else result.textContent = data.message || 'Nie znaleziono takiego lokalu na liście wspólnoty.';
    } catch (_) { result.textContent = 'Nie udało się sprawdzić lokalu. Spróbuj ponownie.'; }
  });
})();
