(() => {
  'use strict';
  const panel = document.querySelector('[data-announcements]');
  if (!panel) return;
  const list = panel.querySelector('[data-ann-list]');
  const form = panel.querySelector('[data-ann-form]');
  const feedback = panel.querySelector('[data-ann-form-result]');
  const current = panel.querySelector('[data-ann-current]');
  const archive = panel.querySelector('[data-ann-archive]');
  const api = panel.dataset.announcements;
  const admin = panel.dataset.annAdmin;
  const csrf = form?.querySelector('[name=_csrf]').value;
  let archived = false; let revision = 0; let formRevision = 0;
  if (form) form.addEventListener('input', () => { formRevision++; });
  const put = (parent, tag, value) => { const el = document.createElement(tag); el.textContent = value; parent.append(el); return el; };
  const button = (parent, label) => { const el = put(parent, 'button', label); el.type = 'button'; el.className = 'btn'; return el; };
  const post = async (url, values = {}) => {
    const body = new URLSearchParams({_csrf: csrf, ...values});
    const response = await fetch(url, {method: 'POST', headers: {'Accept': 'application/json'}, body});
    const data = await response.json();
    if (!response.ok) throw new Error(data.message || 'Nie udało się wykonać działania.');
    return data;
  };
  const date = value => new Date(value).toLocaleString('pl-PL', {timeZone: 'Europe/Warsaw'});
  async function load() {
    const requestRevision = ++revision;
    list.textContent = 'Ładowanie ogłoszeń…';
    current.setAttribute('aria-pressed', String(!archived)); archive.setAttribute('aria-pressed', String(archived));
    try {
      const response = await fetch(api + (archived ? '?tab=archiwum' : ''), {headers: {'Accept': 'application/json'}});
      if (!response.ok) throw new Error();
      const data = await response.json();
      if (requestRevision !== revision) return;
      list.replaceChildren();
      if (!data.announcements.length) { put(list, 'p', archived ? 'Archiwum jest puste.' : 'Nie ma ogłoszeń.'); return; }
      data.announcements.forEach(a => {
        const card = document.createElement('article'); card.className = 'card stack';
        put(card, 'h3', a.title);
        const states = {draft:'Szkic', scheduled:'Zaplanowane', published:'Opublikowane', archived:'Archiwalne'};
        let meta = states[a.state] || a.state;
        if (a.pinned) meta += ' · Przypięte';
        if (a.edited) meta += ' · Edytowane';
        if (a.published_at) meta += ' · ' + date(a.published_at);
        if (a.publish_at && a.state === 'scheduled') meta += ' · publikacja ' + date(a.publish_at);
        if (a.expires_at) meta += ' · ważne do ' + date(a.expires_at);
        put(card, 'p', meta).className = 'muted';
        put(card, 'p', a.body).style.whiteSpace = 'pre-wrap';
        if (data.can_manage && form && !archived) {
          const actions = document.createElement('div'); actions.className = 'row'; card.append(actions);
          const message = put(card, 'div', ''); message.setAttribute('role', 'status');
          const action = async (path, values = {}, source) => { try { await post(`${admin}/${a.id}/${path}`, values); await load(); } catch (error) { message.textContent = error.message; if (source) source.disabled = false; } };
          if (a.state === 'draft' || a.state === 'scheduled') {
            button(actions, 'Podgląd publikacji').addEventListener('click', async event => {
              const source = event.currentTarget; source.disabled = true; message.textContent = 'Przygotowanie podglądu…';
              try {
                const p = await post(`${admin}/${a.id}/podglad`);
                message.replaceChildren();
                put(message, 'p', `Odbiorcy: ${p.recipients}. Dostarczenie: ${p.deliver === 'email' ? 'aplikacja i e-mail' : 'tylko aplikacja'}. Publikacja: ${p.when}. Lista odbiorców może się zmienić przed publikacją.`);
                if (p.sample.length) put(message, 'p', 'Przykładowi odbiorcy: ' + p.sample.join(', '));
                const confirm = button(message, 'Potwierdź publikację'); confirm.className = 'btn primary';
                confirm.addEventListener('click', () => { confirm.disabled = true; action('publikuj', {confirm:'1'}, confirm); });
              } catch (error) { message.textContent = error.message; }
              finally { source.disabled = false; }
            });
          }
          const edit = document.createElement('details'); card.append(edit); put(edit, 'summary', 'Edytuj ogłoszenie');
          const editForm = document.createElement('form'); editForm.className = 'stack'; edit.append(editForm);
          const field = (name, label, value, multiline) => {
            const group = document.createElement('div'); group.className = 'field';
            const control = document.createElement(multiline ? 'textarea' : 'input'); control.id = `announcement-${a.id}-${name}`; control.name = name; control.value = value; control.required = true;
            control.maxLength = multiline ? 5000 : 140; if (!multiline) control.minLength = 5;
            const caption = document.createElement('label'); caption.htmlFor = control.id; caption.textContent = label; group.append(caption, control); editForm.append(group);
          };
          field('title', 'Tytuł ogłoszenia', a.title, false); field('body', 'Treść ogłoszenia', a.body, true);
          const save = document.createElement('button'); save.type = 'submit'; save.className = 'btn'; save.textContent = 'Zapisz zmiany ogłoszenia'; editForm.append(save);
          editForm.addEventListener('submit', async event => {
            event.preventDefault(); save.disabled = true;
            const values = {title: editForm.elements.title.value, body: editForm.elements.body.value};
            editForm.elements.title.disabled = true; editForm.elements.body.disabled = true;
            try { await post(`${admin}/${a.id}`, values); await load(); }
            catch (error) { message.textContent = error.message; save.disabled = false; editForm.elements.title.disabled = false; editForm.elements.body.disabled = false; }
          });
          button(actions, a.pinned ? 'Odepnij' : 'Przypnij').addEventListener('click', event => { event.currentTarget.disabled = true; action('przypnij', {pinned: a.pinned ? '0' : '1'}, event.currentTarget); });
          button(actions, 'Archiwizuj').addEventListener('click', event => {
            const source = event.currentTarget; source.disabled = true; message.replaceChildren(); put(message, 'p', 'Ogłoszenie zostanie przeniesione do archiwum.');
            const confirm = button(message, 'Potwierdź archiwizację');
            const cancel = button(message, 'Anuluj archiwizację');
            cancel.addEventListener('click', () => { message.replaceChildren(); source.disabled = false; });
            confirm.addEventListener('click', () => { confirm.disabled = true; action('archiwizuj', {}, confirm); });
          });
        }
        list.append(card);
      });
    } catch (_) { if (requestRevision === revision) list.textContent = 'Nie udało się pobrać ogłoszeń. Spróbuj ponownie.'; }
  }
  panel.hidden = false;
  panel.addEventListener('toggle', () => { if (panel.open) load(); });
  const openFromHash = () => { if (location.hash === '#ogloszenia') { panel.open = true; panel.scrollIntoView(); } };
  window.addEventListener('hashchange', openFromHash); openFromHash();
  current.addEventListener('click', () => { archived = false; load(); });
  archive.addEventListener('click', () => { archived = true; load(); });
  if (form) form.addEventListener('submit', async event => {
    event.preventDefault(); const submit = form.querySelector('button[type=submit]'); submit.disabled = true;
    feedback.textContent = 'Zapisywanie szkicu…';
    const version = formRevision; const body = new FormData(form);
    try {
      const response = await fetch(admin, {method: 'POST', headers: {'Accept':'application/json'}, body});
      const data = await response.json();
      if (!response.ok) { feedback.textContent = data.message || 'Nie udało się zapisać szkicu.'; return; }
      if (formRevision === version) { form.reset(); feedback.textContent = 'Szkic zapisany. Przed publikacją sprawdź odbiorców.'; }
      else feedback.textContent = 'Szkic zapisany. Nowsze zmiany zostały w formularzu; nie są jeszcze zapisane.';
      archived = false; await load();
    } catch (_) { feedback.textContent = 'Nie udało się potwierdzić zapisu. Sprawdź listę przed ponowną próbą.'; }
    finally { submit.disabled = false; }
  });
})();
