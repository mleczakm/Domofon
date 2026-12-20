(() => {
  'use strict';
  const panel = document.querySelector('[data-reminder-panel]');
  if (!panel) return;
  const base = panel.dataset.base, status = panel.querySelector('[data-reminder-status]');
  const actions = panel.querySelector('[data-reminder-actions]'), note = panel.querySelector('#reminder-note');
  const preview = panel.querySelector('[data-reminder-preview-box]'), send = panel.querySelector('[data-reminder-send]');
  const buttons = [...panel.querySelectorAll('[data-reminder-preview]')];
  let selected = '', busy = false, revision = 0;
  const reset = () => { revision++; selected = ''; preview.hidden = true; };
  const setBusy = value => { busy = value; buttons.forEach(button => { button.disabled = value; }); send.disabled = value; };
  const post = async (path, confirm) => {
    const body = new URLSearchParams({_csrf: panel.querySelector('[name=_csrf]').value, note: note.value});
    if (confirm) body.set('confirm', '1');
    const response = await fetch(base + '/' + path, {method: 'POST', headers: {'Accept': 'application/json'}, body});
    const data = await response.json();
    if (!response.ok) throw new Error(data.message || data.errors?.note || 'Operacja jest teraz niedostępna. Odśwież stronę i sprawdź stan sprawy.');
    return data;
  };
  note.addEventListener('input', reset);
  buttons.forEach(button => button.addEventListener('click', async () => {
    if (busy) return;
    reset(); const current = revision; setBusy(true); status.textContent = 'Przygotowywanie podglądu…';
    try {
      const data = await post(button.dataset.reminderPreview + '/podglad', false);
      if (current !== revision) { status.textContent = 'Treść została zmieniona. Przygotuj podgląd ponownie.'; return; }
      if (data.error !== 'confirm_required' || !data.preview) throw new Error('Nie udało się przygotować podglądu.');
      const p = data.preview;
      panel.querySelector('[data-reminder-to]').textContent = p.to_all?.length ? p.to_all.join(', ') : (p.to || '');
      panel.querySelector('[data-reminder-subject]').textContent = p.subject || '';
      panel.querySelector('[data-reminder-body]').textContent = p.body || '';
      panel.querySelector('[data-reminder-scope]').textContent = p.scope || '';
      send.hidden = p.recipient_ok === false;
      selected = button.dataset.reminderPreview; preview.hidden = false;
      status.textContent = send.hidden ? 'Nie skonfigurowano prawidłowego adresu zarządcy. Skontaktuj się z administratorem wspólnoty.' : 'Sprawdź wiadomość przed potwierdzeniem.';
    } catch (error) { status.textContent = error.message || 'Nie udało się pobrać podglądu.'; }
    finally { setBusy(false); }
  }));
  send.addEventListener('click', async () => {
    if (busy || !selected) return;
    const path = selected; setBusy(true); status.textContent = 'Przekazywanie do wysyłki…';
    try {
      const data = await post(path, true);
      if (!data.ok) throw new Error('Nie potwierdzono operacji.');
      reset(); actions.hidden = true;
      status.textContent = 'Przyjęto żądanie. Sprawdź stan wysyłki w historii sprawy; dostarczenie nie jest jeszcze potwierdzone.';
    } catch (error) {
      reset(); actions.hidden = true;
      status.textContent = 'Nie udało się potwierdzić wyniku. Sprawdź historię sprawy przed ponowną próbą.';
    }
  });
  fetch(base + '/przypomnienia', {headers: {'Accept': 'application/json'}}).then(response => {
    if (!response.ok) throw new Error('status'); return response.json();
  }).then(data => {
    if (!data.waiting || data.level < 1) return;
    panel.hidden = false;
    status.textContent = `Oczekiwanie od potwierdzonej wysyłki: ${data.days} dni roboczych.`;
    buttons.forEach(button => { button.hidden = button.dataset.reminderPreview === 'ponaglenie' ? !data.can_nudge : !data.can_escalate; });
    actions.hidden = !data.can_nudge && !data.can_escalate;
    if (data.escalate_reason === 'no_recipient') status.textContent += ' Nie skonfigurowano adresu eskalacji.';
  }).catch(() => { /* The issue remains usable when the optional status is unavailable. */ });
})();
