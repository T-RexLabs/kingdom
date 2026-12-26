import { useEffect, useId, useRef, type ReactNode } from "react";
import { ArrowLeft } from "lucide-react";

/**
 * The run's plan and its decisions, shown in the page in place of the run
 * overview, so the Preview pane can sit beside it: the plan author's
 * showcase is read next to the plan it belongs to.
 */
export function RunPlanView({
  title,
  runTitle,
  onBack,
  children,
}: {
  title: string;
  runTitle: string;
  onBack(): void;
  children: ReactNode;
}) {
  const headingId = useId();
  const sectionRef = useRef<HTMLElement>(null);
  const headingRef = useRef<HTMLHeadingElement>(null);
  // Focus moves to the view unless an approval it holds already took it.
  useEffect(() => {
    if (!sectionRef.current?.contains(document.activeElement)) headingRef.current?.focus({ preventScroll: true });
  }, []);
  return (
    <section ref={sectionRef} aria-labelledby={headingId} className="mx-auto w-full max-w-3xl space-y-6">
      <button
        type="button"
        onClick={onBack}
        className="inline-flex min-h-9 max-w-full items-center gap-2 text-sm text-foreground-muted hover:text-foreground"
      >
        <ArrowLeft aria-hidden="true" size={15} className="shrink-0" />
        <span className="truncate">Back to {runTitle}</span>
      </button>
      <h1 id={headingId} ref={headingRef} tabIndex={-1} className="text-2xl font-semibold text-foreground outline-none">
        {title}
      </h1>
      {children}
    </section>
  );
}
