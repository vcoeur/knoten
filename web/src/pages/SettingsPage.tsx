import type { ReactNode } from "react";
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
      <Section title={texts.sync.title}>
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

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <section aria-label={title} className="mb-8">
      <h2 className="mb-2 border-b pb-1 font-semibold">{title}</h2>
      {children}
    </section>
  );
}
