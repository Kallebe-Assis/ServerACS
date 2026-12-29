'use strict';
// Aparência: '' = acompanha o sistema, 'light' ou 'dark'. Roda antes de a página pintar, para não piscar na cor errada.
const DARK = matchMedia('(prefers-color-scheme: dark)');
const themePref = () => { try { return localStorage.getItem('qacs_theme') || ''; } catch (_) { return ''; } };
function setTheme(t) {
  t = t === 'light' || t === 'dark' ? t : '';
  try { t ? localStorage.setItem('qacs_theme', t) : localStorage.removeItem('qacs_theme'); } catch (_) { /* navegador sem armazenamento: vale só nesta aba */ }
  paintTheme(t);
}
function paintTheme(t) {
  const r = document.documentElement, now = t || (DARK.matches ? 'dark' : 'light');
  if (r.dataset.theme && r.dataset.theme !== now) { r.classList.add('theming'); setTimeout(() => r.classList.remove('theming'), 300); }
  r.dataset.theme = now;
  document.querySelector('meta[name=theme-color]').content = now === 'dark' ? '#0b0e1d' : '#f3f5fa';
}
DARK.addEventListener('change', () => paintTheme(themePref()));
paintTheme(themePref());
