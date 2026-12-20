(() => {
  'use strict';
  const overview = document.querySelector('[data-account-overview]');
  const settings = document.querySelector('[data-account-settings]');
  const heading = document.querySelector('[data-account-heading]');
  const navigation = document.querySelector('[data-account-navigation]');
  if (overview && settings && heading && navigation) {
    const showingSettings = new URLSearchParams(location.search).get('ustawienia') === '1';
    overview.hidden = showingSettings;
    settings.hidden = !showingSettings;
    if (showingSettings) {
      settings.open = true;
      settings.classList.add('account-settings-page');
      settings.querySelector('[data-account-settings-summary]').hidden = true;
      heading.textContent = 'Ustawienia konta';
      navigation.textContent = 'Wróć do konta';
      navigation.href = '/konto?lista=1';
      document.title = 'Ustawienia konta — Domofon';
    }
  }
})();
