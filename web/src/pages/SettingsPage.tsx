import { type ReactNode, useEffect, useRef } from "react";
import { Link, useLocation } from "react-router";

import { usePageTitle } from "../components/basics";
import { Devices, Logins, Tokens } from "../components/SettingsAccess";
import { Appearance, Formatting, Shortcuts } from "../components/SettingsAppearance";
import { Check, ServerStatus } from "../components/SettingsServer";
import { SyncWithServer } from "../components/SettingsSync";
import { useTexts } from "../preferences";

export function SettingsPage() {
  const texts = useTexts();
  usePageTitle(texts.settings.title);
  return (
    <div className="mx-auto max-w-3xl">
      <h1 className="mb-4 text-lg font-semibold">{texts.settings.title}</h1>
      <Section title={texts.settings.schema}>
        <p className="mb-2 text-sm text-muted-foreground">{texts.schema.settingsHelp}</p>
        <div className="flex flex-wrap gap-2">
          <Link to="/schema" className="button button-plain">
            {texts.schema.open}
          </Link>
          <Link to="/problems" className="button button-plain">
            {texts.problems.title}
          </Link>
        </div>
      </Section>
      <Section title={texts.settings.appearance}>
        <Appearance />
      </Section>
      <Section title={texts.settings.shortcuts}>
        <Shortcuts />
      </Section>
      <Section title={texts.settings.formatting}>
        <Formatting />
      </Section>
      <Section title={texts.settings.sessions}>
        <Logins />
      </Section>
      <Section title={texts.settings.tokens}>
        <Tokens />
      </Section>
      <Section title={texts.settings.devices}>
        <Devices />
      </Section>
      <Section title={texts.sync.title} id="sync">
        <SyncWithServer />
      </Section>
      <Section title={texts.settings.server}>
        <ServerStatus />
      </Section>
      <Section title={texts.settings.check}>
        <Check />
      </Section>
    </div>
  );
}

/**
 * Shows the section that the address names after its `#`, with the keyboard at its heading. The sections above get their content later,
 * so it is brought back into view until the user scrolls, clicks or types.
 */
function useSectionFromAddress(id: string | undefined) {
  const heading = useRef<HTMLHeadingElement>(null);
  const isWanted = useLocation().hash === `#${id}`;
  useEffect(() => {
    const element = heading.current;
    if (!isWanted || !element) return;
    let shown = { position: 0, height: 0 };
    const show = () => {
      element.scrollIntoView();
      shown = { position: window.scrollY, height: document.body.offsetHeight };
    };
    const observer = new ResizeObserver(show);
    const stop = () => observer.disconnect();
    const onScroll = () => {
      // With another height, it can be the browser that has scrolled, and the observer comes next.
      const isByUser = window.scrollY !== shown.position && document.body.offsetHeight === shown.height;
      if (isByUser) stop();
    };
    const onInput = (event: Event) => {
      // The login window can come first, and what is typed there says nothing about this page.
      if (!(event.target as Element).closest("dialog")) stop();
    };
    element.focus({ preventScroll: true });
    show();
    observer.observe(document.body);
    window.addEventListener("scroll", onScroll);
    window.addEventListener("pointerdown", onInput);
    window.addEventListener("keydown", onInput);
    return () => {
      stop();
      window.removeEventListener("scroll", onScroll);
      window.removeEventListener("pointerdown", onInput);
      window.removeEventListener("keydown", onInput);
    };
  }, [isWanted]);
  return heading;
}

/** With an `id`, an address can lead to it. */
function Section({ title, id, children }: { title: string; id?: string; children: ReactNode }) {
  const heading = useSectionFromAddress(id);
  return (
    <section aria-label={title} className="mb-8">
      <h2 ref={heading} id={id} tabIndex={-1} className="mb-2 scroll-mt-3 border-b pb-1 font-semibold outline-none">
        {title}
      </h2>
      {children}
    </section>
  );
}
