import { useInfiniteQuery, useQuery } from "@tanstack/react-query";
import { apiFetch } from "./client";
import { refetchOnMountQueryOptions } from "./query-freshness";
import type { components } from "./schema";

type Connection = components["schemas"]["Connection"];
type RepositoryPage = components["schemas"]["RepositoryPage"];
type IssuePage = components["schemas"]["IssuePage"];
type IssuePreview = components["schemas"]["IssuePreview"];
export type IssueStateFilter = "open" | "closed" | "all";

export const connectionKeys = {
  list: () => ["connections"] as const,
};

/**
 * The operator's configured external connections.
 *
 * This entry is the only copy of the list. Every surface reads it — the
 * Connections page that manages them and the issue picker that merely asks
 * "is anything connected?" — and every mutation invalidates it, so no surface
 * can hold a private view that disagrees with another.
 *
 * Mounting re-reads on top of that, because a connection's health can regress
 * on GitHub's side without any local mutation to invalidate against.
 */
export function useConnections(options?: { enabled?: boolean }) {
  return useQuery({
    queryKey: connectionKeys.list(),
    queryFn: () => apiFetch<{ items: Connection[] }>("/connections"),
    enabled: options?.enabled ?? true,
    ...refetchOnMountQueryOptions,
  });
}

// GitHub browsing for the issue picker. Its own key root, so invalidating the
// connection list doesn't refetch every page the picker has open.
export const issuePickerKeys = {
  repositories: (connectionId: string, search: string) => ["issue-picker", connectionId, "repositories", search] as const,
  issues: (connectionId: string, repositoryId: string, state: IssueStateFilter, search: string) =>
    ["issue-picker", connectionId, repositoryId, "issues", state, search] as const,
  preview: (connectionId: string, repositoryId: string, issueNumber: number, includeComments: boolean) =>
    ["issue-picker", connectionId, repositoryId, "preview", issueNumber, includeComments] as const,
};

// Results live only while the picker is open. Reopening starts fresh, and a
// page that lands after it closed is dropped. While open, nothing refetches in
// the background: each refetch would reread every loaded page from GitHub's
// rate-limited API. Nor does a failure retry by itself: a rate limit would only
// spend more of it. The picker's Retry button refetches on request.
const pickerCache = { gcTime: 0, staleTime: Infinity, retry: false };

const cursorParam = (cursor?: string) => (cursor?.trim() ? cursor : undefined);

export function useGitHubRepositories(connectionId: string, search: string) {
  return useInfiniteQuery({
    queryKey: issuePickerKeys.repositories(connectionId, search),
    queryFn: ({ pageParam, signal }: { pageParam?: string; signal: AbortSignal }) =>
      apiFetch<RepositoryPage>(`/connections/${connectionId}/repositories`, {
        signal,
        params: { cursor: cursorParam(pageParam), search: search || undefined },
      }),
    enabled: Boolean(connectionId),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (lastPage) => cursorParam(lastPage.next_cursor),
    ...pickerCache,
  });
}

export function useGitHubIssues(connectionId: string, repositoryId: string, state: IssueStateFilter, search: string) {
  return useInfiniteQuery({
    queryKey: issuePickerKeys.issues(connectionId, repositoryId, state, search),
    queryFn: ({ pageParam, signal }: { pageParam?: string; signal: AbortSignal }) =>
      apiFetch<IssuePage>(`/connections/${connectionId}/repositories/${repositoryId}/issues`, {
        signal,
        params: { cursor: cursorParam(pageParam), state, search: search || undefined },
      }),
    enabled: Boolean(connectionId && repositoryId),
    initialPageParam: undefined as string | undefined,
    getNextPageParam: (lastPage) => cursorParam(lastPage.next_cursor),
    ...pickerCache,
  });
}

export function useGitHubIssuePreview(connectionId: string, repositoryId: string, issueNumber: number | undefined, includeComments: boolean) {
  return useQuery({
    queryKey: issuePickerKeys.preview(connectionId, repositoryId, issueNumber ?? 0, includeComments),
    queryFn: ({ signal }) =>
      apiFetch<IssuePreview>(`/connections/${connectionId}/repositories/${repositoryId}/issues/${issueNumber}/preview`, {
        signal,
        params: { include_comments: includeComments },
      }),
    enabled: Boolean(connectionId && repositoryId && issueNumber),
    ...pickerCache,
  });
}
