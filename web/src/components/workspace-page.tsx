import type { ReactNode } from "react";
import { cn } from "@/lib/utils";
import type { WashShape } from "@/theme";
import { PageContent, PageHeader } from "./page-layout";
import { PageTitle } from "./page-title";

/** Shared hierarchy for collection/settings screens; workflow and chat own
 * their specialized workspaces while retaining the same shell and tokens. */
export function WorkspacePage({
  section,
  eyebrow,
  title,
  wash,
  description,
  back,
  actions,
  contentClassName,
  children,
}: {
  section: string;
  eyebrow: string;
  title: string;
  wash: WashShape;
  description?: string;
  /** A way back to where the person came from, above the title. */
  back?: ReactNode;
  actions?: ReactNode;
  contentClassName?: string;
  children: ReactNode;
}) {
  return (
    <div className="flex h-full min-h-0 flex-col">
      <PageHeader>
        <span className="text-sm text-foreground-muted">{section}</span>
      </PageHeader>
      <PageContent className={cn("py-8 sm:py-10", contentClassName)}>
        <div className="mx-auto w-full max-w-6xl">
          {back && <div className="mb-5">{back}</div>}
          <div className="mb-8 flex flex-wrap items-start justify-between gap-5">
            <PageTitle eyebrow={eyebrow} title={title} wash={wash} description={description} />
            {actions && (
              <div className="flex flex-wrap items-center gap-2">{actions}</div>
            )}
          </div>
          {children}
        </div>
      </PageContent>
    </div>
  );
}
