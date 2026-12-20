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
  const localInput = value => {
    if (!value) return '';
    const parts = new Intl.DateTimeFormat('en-CA', {timeZone: 'Europe/Warsaw', year: 'numeric', month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit', hourCycle: 'h23'}).formatToParts(new Date(value));
    const part = name => parts.find(item => item.type === name).value;
    return `${part('year')}-${part('month')}-${part('day')}T${part('hour')}:${part('minute')}`;
  };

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
          const field = (name, label, control) => {
            const group = document.createElement('div'); group.className = 'field';
            control.id = `announcement-${a.id}-${name}`; control.name = name;
            const caption = document.createElement('label'); caption.htmlFor = control.id; caption.textContent = label;
            group.append(caption, control); editForm.append(group); return control;
          };
          const title = document.createElement('input'); title.value = a.title; title.required = true; title.minLength = 5; title.maxLength = 140;
          field('title', 'Tytuł ogłoszenia', title);
          const content = document.createElement('textarea'); content.value = a.body; content.required = true; content.maxLength = 5000;
          field('body', 'Treść ogłoszenia', content);
          const choose = (name, label, options, value) => {
            const select = document.createElement('select');
            options.forEach(([key, text]) => { const option = document.createElement('option'); option.value = key; option.textContent = text; select.append(option); });
            select.value = value; return field(name, label, select);
          };
          const when = (name, label, value) => {
            const input = document.createElement('input'); input.type = 'datetime-local'; input.value = localInput(value); return field(name, label, input);
          };
          if (a.state === 'draft' || a.state === 'scheduled') {
            const audience = choose('audience', 'Odbiorcy ogłoszenia', [['all', 'Wszyscy mieszkańcy'], ['owners', 'Właściciele'], ['residents', 'Mieszkańcy'], ['units', 'Wybrane lokale']], a.audience);
            const units = document.createElement('input'); units.type = 'text'; units.value = (a.units || []).join(', ');
            field('units_list', 'Numery lokali ogłoszenia', units);
            const updateUnits = () => { units.required = audience.value === 'units'; };
            audience.addEventListener('change', updateUnits); updateUnits();
            when('publish_at', 'Publikacja ogłoszenia (czas Warszawy)', a.publish_at);
            choose('deliver', 'Powiadomienie o ogłoszeniu', [['app', 'Tylko w aplikacji'], ['email', 'W aplikacji i e-mailem']], a.deliver);
          } else {
            put(editForm, 'p', 'Po publikacji nie można zmienić odbiorców ani sposobu dostarczenia.');
          }
          when('expires_at', 'Wygaśnięcie ogłoszenia (czas Warszawy)', a.expires_at);
          const initialValues = Object.fromEntries(new FormData(editForm));
          const save = document.createElement('button'); save.type = 'submit'; save.className = 'btn'; save.textContent = 'Zapisz zmiany ogłoszenia'; editForm.append(save);
          editForm.addEventListener('submit', async event => {
            event.preventDefault();
            const values = Object.fromEntries(new FormData(editForm));
            Object.keys(values).forEach(key => { if (values[key] === initialValues[key]) delete values[key]; });
            if (!Object.keys(values).length) { message.textContent = 'Dane ogłoszenia nie zostały zmienione.'; return; }
            const controls = Array.from(editForm.elements); controls.forEach(control => { control.disabled = true; });
            try { await post(`${admin}/${a.id}`, values); await load(); }
            catch (error) { message.textContent = error.message; controls.forEach(control => { control.disabled = false; }); }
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
