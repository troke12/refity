import { useMemo } from 'react';
import { useSearchParams } from 'react-router-dom';

export const PAGE_SIZE = 20;

const compare = (a, b) => (typeof a === 'string' ? a.localeCompare(b, 'en', { numeric: true }) : a - b);

// Search, sorting and paging of a list. It is kept in the address, so going back from a detail page or
// reloading shows the same place again.
//
// columns maps a column to the value it sorts by; textOf returns what the search looks at.
export function useListView(items, { columns, textOf, defaultSort }) {
  const [params, setParams] = useSearchParams();
  const search = params.get('q') || '';
  const query = search.trim().toLowerCase();
  const isSorted = Object.hasOwn(columns, params.get('sort'));
  const sort = isSorted ? params.get('sort') : defaultSort;
  // Names start at A, numbers and dates at the top end.
  const startsDescending = (column) => column !== 'name';
  const descending = isSorted && params.has('order') ? params.get('order') === 'desc' : startsDescending(sort);

  const matching = useMemo(() => {
    const value = columns[sort];
    return items
      .filter((item) => !query || textOf(item).toLowerCase().includes(query))
      .sort((a, b) => (descending ? -1 : 1) * compare(value(a), value(b)) || compare(columns.name(a), columns.name(b)));
  }, [items, query, sort, descending, columns, textOf]);

  const lastPage = Math.max(0, Math.ceil(matching.length / PAGE_SIZE) - 1);
  const page = Math.min(lastPage, Math.max(0, (Number.parseInt(params.get('page'), 10) || 1) - 1));

  const change = (changes) => setParams((previous) => {
    const next = new URLSearchParams(previous);
    Object.entries(changes).forEach(([key, value]) => (value ? next.set(key, value) : next.delete(key)));
    return next;
  }, { replace: true });

  return {
    search,
    query,
    sort,
    descending,
    page,
    total: matching.length,
    visible: matching.slice(page * PAGE_SIZE, (page + 1) * PAGE_SIZE),
    setSearch: (q) => change({ q, page: null }),
    setPage: (n) => change({ page: n > 0 ? String(n + 1) : null }),
    sortBy: (column) => {
      const down = column === sort ? !descending : startsDescending(column);
      change({ sort: column, order: down ? 'desc' : 'asc', page: null });
    },
  };
}
