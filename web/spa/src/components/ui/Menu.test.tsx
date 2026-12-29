import { render, screen, waitFor } from '@testing-library/react';
import userEvent from '@testing-library/user-event';
import { Link, MemoryRouter, Route, Routes } from 'react-router-dom';
import { expect, it } from 'vitest';
import { Menu, MenuItem } from './Menu';

it('skips disabled actions and never follows a disabled link by pointer', async () => {
  const user = userEvent.setup();
  render(
    <MemoryRouter>
      <Menu trigger={<button>Actions</button>}>
        <MenuItem>First</MenuItem>
        <MenuItem disabled asChild><Link to="/restricted">Restricted</Link></MenuItem>
        <MenuItem>Last</MenuItem>
      </Menu>
      <Routes>
        <Route path="/" element={<p>Current page</p>} />
        <Route path="/restricted" element={<p>Restricted page</p>} />
      </Routes>
    </MemoryRouter>,
  );
  const trigger = screen.getByRole('button', { name: 'Actions' });
  trigger.focus();
  await user.keyboard('{Enter}');
  await waitFor(() => expect(screen.getByRole('menuitem', { name: 'First' })).toHaveFocus());
  await user.keyboard('{ArrowDown}');
  await waitFor(() => expect(screen.getByRole('menuitem', { name: 'Last' })).toHaveFocus());
  await user.click(screen.getByRole('menuitem', { name: 'Restricted' }));
  await user.keyboard('{Escape}');
  await waitFor(() => expect(trigger).toHaveFocus());
  expect(screen.getByText('Current page')).toBeVisible();
});
