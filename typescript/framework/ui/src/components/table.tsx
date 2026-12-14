import type { ComponentProps, ComponentPropsWithoutRef, ReactNode, TdHTMLAttributes, ThHTMLAttributes } from 'react';
import { cx } from '../class-names';
import { Box, type BoxProps } from '../layout';
import styles from './table.module.css';

type TableVariant = 'simple' | 'striped';
type TableSize = 'sm' | 'md' | 'lg';

/** Props for the Table component, a data table with simple and striped variants. */
export interface TableProps extends BoxProps {
  variant?: TableVariant;
  size?: TableSize;
  children?: ReactNode;
}

/** Props for the TableHead section. */
export interface TableHeadProps extends ComponentPropsWithoutRef<'thead'> {
  children?: ReactNode;
}

/** Props for the TableBody section. */
export interface TableBodyProps extends ComponentPropsWithoutRef<'tbody'> {
  children?: ReactNode;
}

/** Props for the TableFoot section. */
export interface TableFootProps extends ComponentPropsWithoutRef<'tfoot'> {
  children?: ReactNode;
}

/** Props for a table row with optional selected state. */
export interface TableRowProps extends ComponentPropsWithoutRef<'tr'> {
  children?: ReactNode;
  isSelected?: boolean;
}

/** Props for a table data cell with optional numeric alignment. */
export interface TableCellProps extends TdHTMLAttributes<HTMLTableCellElement> {
  children?: ReactNode;
  isNumeric?: boolean;
}

/** Props for a table header cell with optional sorting controls. */
export interface TableHeaderCellProps extends ThHTMLAttributes<HTMLTableHeaderCellElement> {
  children?: ReactNode;
  isNumeric?: boolean;
  isSortable?: boolean;
  sortDirection?: 'asc' | 'desc' | null;
  onSort?: () => void;
}

const sortAscIcon = (
  <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>Sort Ascending</title>
    <path d='M12 5v14M5 12l7-7 7 7' />
  </svg>
);

const sortDescIcon = (
  <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>Sort Descending</title>
    <path d='M12 5v14M19 12l-7 7-7-7' />
  </svg>
);

const sortNeutralIcon = (
  <svg viewBox='0 0 24 24' fill='none' stroke='currentColor' strokeWidth='2' aria-hidden='true'>
    <title>Sortable</title>
    <path d='M12 5v14M8 9l4-4 4 4M8 15l4 4 4-4' />
  </svg>
);

const getSortIcon = (direction: 'asc' | 'desc' | null) => {
  if (direction === 'asc') return sortAscIcon;
  if (direction === 'desc') return sortDescIcon;
  return sortNeutralIcon;
};

/** Renders a data table inside a horizontally scrollable container. */
export function Table({
  variant = 'simple',
  size = 'md',
  children,
  className,
  ...props
}: TableProps & ComponentProps<typeof Box>) {
  return (
    <Box {...props} className={cx(styles['pui-table-container'], className)}>
      <table className={styles['pui-table']} data-variant={variant} data-size={size}>
        {children}
      </table>
    </Box>
  );
}

/** Renders the thead section of a Table. */
export function TableHead({ children, className, ...props }: TableHeadProps) {
  return (
    <thead {...props} className={cx(styles['pui-table-head'], className)}>
      {children}
    </thead>
  );
}

/** Renders the tbody section of a Table. */
export function TableBody({ children, className, ...props }: TableBodyProps) {
  return (
    <tbody {...props} className={cx(styles['pui-table-body'], className)}>
      {children}
    </tbody>
  );
}

/** Renders the tfoot section of a Table. */
export function TableFoot({ children, className, ...props }: TableFootProps) {
  return (
    <tfoot {...props} className={cx(styles['pui-table-foot'], className)}>
      {children}
    </tfoot>
  );
}

/** Renders a table row with hover highlighting and optional selected state. */
export function TableRow({ children, isSelected, className, ...props }: TableRowProps) {
  return (
    <tr {...props} className={cx(styles['pui-table-row'], className)} data-selected={isSelected || undefined}>
      {children}
    </tr>
  );
}

/** Renders a table data cell with optional right-aligned numeric formatting. */
export function TableCell({ children, isNumeric, className, ...props }: TableCellProps) {
  return (
    <td {...props} className={cx(styles['pui-table-cell'], className)} data-numeric={isNumeric || undefined}>
      {children}
    </td>
  );
}

/** Renders a table header cell with optional sort direction indicator. */
export function TableHeaderCell({
  children,
  isNumeric,
  isSortable,
  sortDirection,
  onSort,
  className,
  ...props
}: TableHeaderCellProps) {
  return (
    <th
      onClick={isSortable ? onSort : undefined}
      {...props}
      className={cx(styles['pui-table-header-cell'], className)}
      data-numeric={isNumeric || undefined}
      data-sortable={isSortable || undefined}
    >
      {children}
      {!!isSortable && (
        <span className={styles['pui-table-sort-icon']} data-sorted={sortDirection ? '' : undefined}>
          {getSortIcon(sortDirection || null)}
        </span>
      )}
    </th>
  );
}

// Convenience aliases
/** Alias for TableHead. */
export const Thead = TableHead;
/** Alias for TableBody. */
export const Tbody = TableBody;
/** Alias for TableFoot. */
export const Tfoot = TableFoot;
/** Alias for TableRow. */
export const Tr = TableRow;
/** Alias for TableCell. */
export const Td = TableCell;
/** Alias for TableHeaderCell. */
export const Th = TableHeaderCell;
