import { afterEach, describe, expect, it } from 'vitest';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import { Appearance } from './Appearance';
import { ThemeSwitcher } from '../components/ThemeSwitcher';
import { catalogForBrand } from '../ky-ui/themes';

const root = document.documentElement;
const retired = ['tropics', 'tropic-night', 'coffee', 'cyber-punk', 'neon-purple', 'space', 'sky', 'sun', 'cyber', 'oled', 'ocean', 'patina-ky', 'polished-ky'];

describe('Appearance', () => {
  afterEach(() => {
    cleanup();
    localStorage.clear();
    fireEvent(window, new StorageEvent('storage', { key: 'ky_theme' }));
  });

  it('lists the current suite catalog and keeps a saved current choice', () => {
    localStorage.setItem('ky_theme', 'paper');
    fireEvent(window, new StorageEvent('storage', { key: 'ky_theme' }));
    render(<Appearance />);
    expect(screen.getAllByRole('radio')).toHaveLength(catalogForBrand().length + 1);
    expect(screen.getByRole('group', { name: 'Theme' })).toBeTruthy();
    expect(screen.getByRole('radio', { name: /Nord Light/ })).toHaveProperty('checked', true);
    expect(screen.getByRole('radio', { name: /Match system/ })).toHaveProperty('checked', false);
    expect(document.querySelector('[data-ky-preview="keystone-dark"]')).not.toBeNull();
  });

  it.each(retired)('falls back to system Busnes for the retired %s choice', id => {
    render(<Appearance />);
    fireEvent.click(screen.getByRole('radio', { name: /Keystone Dark/ }));
    localStorage.setItem('ky_theme', id);
    fireEvent(window, new StorageEvent('storage', { key: 'ky_theme' }));
    expect(screen.getByRole('radio', { name: /Match system/ })).toHaveProperty('checked', true);
    expect(root.dataset.theme).toBe('busnes-light');
    expect(root.style.getPropertyValue('--bg')).toBe('');
    expect(root.style.getPropertyValue('--ink-strong')).toBe('');
    expect(document.querySelector(`input[value="${id}"]`)).toBeNull();
  });

  it('uses aliases retained in the current catalog', () => {
    localStorage.setItem('ky_theme', 'Forest');
    fireEvent(window, new StorageEvent('storage', { key: 'ky_theme' }));
    render(<Appearance />);
    expect(screen.getByRole('radio', { name: /Forest Dark/ })).toHaveProperty('checked', true);
    expect(root.dataset.theme).toBe('forest');
    expect(root.style.getPropertyValue('--ink-strong')).toBe('#e3f0df');
  });

  it('applies a named palette inline and clears it again for Busnes', () => {
    render(<><ThemeSwitcher /><Appearance /></>);
    expect(screen.getByRole('radio', { name: /Match system/ })).toHaveProperty('checked', true);
    fireEvent.click(screen.getByRole('radio', { name: /Keystone Dark/ }));
    expect(screen.getByLabelText('Color theme')).toHaveProperty('value', 'keystone-dark');
    expect(localStorage.getItem('ky_theme')).toBe('keystone-dark');
    expect(root.dataset.theme).toBe('keystone-dark');
    expect(root.style.getPropertyValue('--bg')).toBe('#13141f');
    expect(root.style.colorScheme).toBe('dark');
    fireEvent.change(screen.getByLabelText('Color theme'), { target: { value: 'busnes-light' } });
    expect(screen.getByRole('radio', { name: /Busnes Light/ })).toHaveProperty('checked', true);
    expect(localStorage.getItem('ky_theme')).toBe('busnes-light');
    expect(root.dataset.theme).toBe('busnes-light');
    expect(root.style.getPropertyValue('--bg')).toBe('');
    expect(root.style.colorScheme).toBe('light');
  });
});
