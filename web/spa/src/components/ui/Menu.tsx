import * as Dropdown from '@radix-ui/react-dropdown-menu';
import type { ComponentProps, MouseEvent, ReactElement, ReactNode } from 'react';

interface MenuProps {
  trigger: ReactElement;
  children: ReactNode;
  label?: ReactNode;
  side?: ComponentProps<typeof Dropdown.Content>['side'];
  align?: ComponentProps<typeof Dropdown.Content>['align'];
}

export function Menu({ trigger, children, label, side = 'bottom', align = 'end' }: MenuProps) {
  return (
    <Dropdown.Root>
      <Dropdown.Trigger asChild>{trigger}</Dropdown.Trigger>
      <Dropdown.Portal>
        <Dropdown.Content className="ui-menu" side={side} align={align} sideOffset={6} collisionPadding={10} loop>
          {label && <Dropdown.Label className="ui-menu-label">{label}</Dropdown.Label>}
          {children}
        </Dropdown.Content>
      </Dropdown.Portal>
    </Dropdown.Root>
  );
}

// A disabled Radix item skips selection, but an asChild link can still navigate.
function preventActivation(event: MouseEvent) {
  event.preventDefault();
  event.stopPropagation();
}

export function MenuItem({ danger, ...props }: ComponentProps<typeof Dropdown.Item> & { danger?: boolean }) {
  return <Dropdown.Item className="ui-menu-item" data-danger={danger} {...props}
    onClickCapture={props.disabled ? preventActivation : props.onClickCapture}
    onAuxClickCapture={props.disabled ? preventActivation : props.onAuxClickCapture} />;
}

export function MenuSeparator() {
  return <Dropdown.Separator className="ui-menu-divider" />;
}
