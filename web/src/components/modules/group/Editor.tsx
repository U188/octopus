'use client';

import { useCallback, useMemo, useRef, useState, type FormEvent } from 'react';
import { AlertTriangle, Check, ChevronDownIcon, Plus, Search, Sparkles, Trash2 } from 'lucide-react';
import { useTranslations } from 'next-intl';
import * as AccordionPrimitive from '@radix-ui/react-accordion';
import { useModelChannelList, type LLMChannel } from '@/api/endpoints/model';
import { Button } from '@/components/ui/button';
import { Field, FieldGroup, FieldLabel } from '@/components/ui/field';
import { Input } from '@/components/ui/input';
import { Switch } from '@/components/ui/switch';
import { Accordion, AccordionContent, AccordionItem } from '@/components/ui/accordion';
import { cn } from '@/lib/utils';
import { getModelIcon } from '@/lib/model-icons';
import { SystemPromptMode, type GroupMode } from '@/api/endpoints/group';
import type { SelectedMember } from './ItemList';
import { MemberList } from './ItemList';
import { matchesGroupName, memberKey, normalizeKey, MODE_LABELS } from './utils';
import { Tooltip, TooltipContent, TooltipProvider, TooltipTrigger } from '@/components/animate-ui/components/animate/tooltip';
import { HelpCircle } from 'lucide-react';
import { Checkbox } from '@/components/ui/checkbox';

type ConversationScope = 'user' | 'assistant' | 'reasoning';

type ConversationRewriteRule = {
    id: string;
    scopes: ConversationScope[];
    match: string;
    replacement: string;
};

type ParsedConversationRules = {
    rules: ConversationRewriteRule[];
    unrecognized: Array<{ id: string; value: string }>;
};

const CONVERSATION_SCOPE_ORDER: ConversationScope[] = ['user', 'assistant', 'reasoning'];
const MAX_CONVERSATION_RULES = 256;
const MAX_CONVERSATION_RULE_BYTES = 64000;

function parseConversationRules(value: string): ParsedConversationRules {
    const parsed: ParsedConversationRules = { rules: [], unrecognized: [] };

    value.split(/\r?\n/).forEach((rawLine, lineIndex) => {
        const line = rawLine.trim();
        if (!line) return;

        const scopeEnd = line.indexOf(']');
        if (!line.startsWith('[') || scopeEnd <= 1) {
            parsed.unrecognized.push({ id: `legacy-${lineIndex}`, value: rawLine });
            return;
        }
        const separator = line.indexOf('=>', scopeEnd + 1);
        const ruleText = separator >= 0 ? line.slice(scopeEnd + 1, separator) : line.slice(scopeEnd + 1);
        const replacement = separator >= 0 ? line.slice(separator + 2).trim() : '';

        const rawScopes = line.slice(1, scopeEnd).split(',').map((scope) => scope.trim());
        const scopes = new Set<ConversationScope>();
        let scopesRecognized = true;
        rawScopes.forEach((scope) => {
            if (scope === 'content') {
                scopes.add('user');
                scopes.add('assistant');
            } else if (scope === 'reasoning_content') {
                scopes.add('reasoning');
            } else if (CONVERSATION_SCOPE_ORDER.includes(scope as ConversationScope)) {
                scopes.add(scope as ConversationScope);
            } else {
                scopesRecognized = false;
            }
        });

        const match = ruleText.trim();
        if (!scopesRecognized || scopes.size === 0 || !match) {
            parsed.unrecognized.push({ id: `legacy-${lineIndex}`, value: rawLine });
            return;
        }

        parsed.rules.push({
            id: `initial-${lineIndex}`,
            scopes: CONVERSATION_SCOPE_ORDER.filter((scope) => scopes.has(scope)),
            match,
            replacement,
        });
    });

    return parsed;
}

function serializeConversationRules(state: ParsedConversationRules): string {
    const structured = state.rules.map((rule) => {
        const scopes = CONVERSATION_SCOPE_ORDER.filter((scope) => rule.scopes.includes(scope));
        return `[${scopes.join(',')}] ${rule.match.trim()} => ${rule.replacement}`;
    });
    return [...structured, ...state.unrecognized.map((line) => line.value)].join('\n');
}



export type GroupEditorValues = {
    name: string;
    match_regex: string;
    mode: GroupMode;
    first_token_time_out: number;
    session_keep_time: number;
    retry_enabled: boolean;
    max_retries: number;
    system_prompt_mode: SystemPromptMode;
    system_prompt: string;
    system_prompt_sanitize_fingerprints: boolean;
    system_prompt_fingerprint_rules: string;
    conversation_rewrite_rules: string;
    members: SelectedMember[];
};

function ModelPickerSection({
    modelChannels,
    selectedMembers,
    onAdd,
    onAutoAdd,
    autoAddDisabled,
}: {
    modelChannels: LLMChannel[];
    selectedMembers: SelectedMember[];
    onAdd: (channel: LLMChannel) => void;
    onAutoAdd: () => void;
    autoAddDisabled: boolean;
}) {
    const t = useTranslations('group');
    const [searchKeyword, setSearchKeyword] = useState('');

    const selectedKeys = useMemo(() => new Set(selectedMembers.map(memberKey)), [selectedMembers]);
    const normalizedSearch = searchKeyword.trim().toLowerCase();

    const channels = useMemo(() => {
        const byId = new Map<number, { id: number; name: string; models: LLMChannel[] }>();
        modelChannels.forEach((mc) => {
            const existing = byId.get(mc.channel_id);
            if (existing) existing.models.push(mc);
            else byId.set(mc.channel_id, { id: mc.channel_id, name: mc.channel_name, models: [mc] });
        });

        return Array.from(byId.values())
            .map((c) => ({ ...c, models: [...c.models].sort((a, b) => a.name.localeCompare(b.name)) }))
            .sort((a, b) => a.id - b.id);
    }, [modelChannels]);

    const filteredChannels = useMemo(() => {
        if (!normalizedSearch) return channels;
        return channels.reduce<typeof channels>((acc, channel) => {
            if (channel.name.toLowerCase().includes(normalizedSearch)) {
                acc.push(channel);
                return acc;
            }

            const models = channel.models.filter((model) => model.name.toLowerCase().includes(normalizedSearch));
            if (models.length > 0) acc.push({ ...channel, models });
            return acc;
        }, []);
    }, [channels, normalizedSearch]);

    const modelSourceLabel = (model: LLMChannel) => [model.site_name, model.site_account_name, model.site_group_name]
        .map((value) => value?.trim())
        .filter(Boolean)
        .join(' / ');

    return (
        <div className="rounded-xl border border-border/50 bg-muted/30 flex flex-col min-h-[70dvh] md:min-h-0">
            <div className="grid grid-cols-[1fr_auto_1fr] items-center gap-2 px-3 py-2 border-b border-border/30 bg-muted/50">
                <span className="min-w-0 justify-self-start text-sm font-medium text-foreground">
                    {t('form.addItem')}
                </span>

                <div className="relative justify-self-center w-30">
                    <Search className="pointer-events-none absolute left-2 top-1/2 size-3.5 -translate-y-1/2 text-muted-foreground" />
                    <Input
                        value={searchKeyword}
                        onChange={(event) => setSearchKeyword(event.target.value)}
                        className="h-6 rounded-lg border-border/60 bg-background/70 pl-7 pr-2 text-xs shadow-none focus-visible:border-border/60 focus-visible:ring-0"
                        aria-label="search"
                    />
                </div>

                <button
                    type="button"
                    onClick={onAutoAdd}
                    className={cn(
                        'justify-self-end shrink-0 flex items-center gap-1 px-2 py-1 rounded-lg text-xs font-medium transition-colors',
                        autoAddDisabled
                            ? 'text-muted-foreground/50 cursor-not-allowed'
                            : 'hover:bg-muted text-muted-foreground hover:text-foreground'
                    )}
                    disabled={autoAddDisabled}
                    title={t('form.autoAdd')}
                >
                    <Sparkles className="size-3.5" />
                    <span>{t('form.autoAdd')}</span>
                </button>
            </div>

            <div className="flex-1 min-h-0 overflow-y-auto p-2">
                <Accordion type="multiple" className="w-full space-y-2">
                    {filteredChannels.map((channel) => {
                        const total = channel.models.length;
                        const selectedCount = channel.models.reduce(
                            (acc, m) => acc + (selectedKeys.has(memberKey(m)) ? 1 : 0),
                            0
                        );
                        const available = total - selectedCount;

                        return (
                            <AccordionItem key={channel.id} value={`channel-${channel.id}`}>
                                <AccordionPrimitive.Header className="rounded-lg bg-muted sticky top-0 z-10 flex px-2 overflow-hidden">
                                    <AccordionPrimitive.Trigger className="flex flex-1 min-w-0 items-center gap-4 py-4 text-left text-sm transition-all outline-none focus-visible:ring-[3px] disabled:pointer-events-none disabled:opacity-50 [&[data-state=open]>svg]:rotate-180">
                                        <span className="truncate">{channel.name}</span>
                                        <span className="text-xs text-muted-foreground shrink-0">
                                            {available}/{total}
                                        </span>
                                        <ChevronDownIcon className="text-muted-foreground pointer-events-none size-4 shrink-0 transition-transform duration-200" />
                                    </AccordionPrimitive.Trigger>
                                </AccordionPrimitive.Header>
                                <AccordionContent className="px-2 pt-2">
                                    <div className="flex flex-col gap-1.5">
                                        {channel.models.map((m) => {
                                            const isSelected = selectedKeys.has(memberKey(m));
                                            const { Avatar } = getModelIcon(m.name);
                                            const sourceLabel = modelSourceLabel(m);
                                            const isSiteChannel = m.site_id != null;
                                            const suffix = [sourceLabel, isSiteChannel ? null : m.endpoint_type?.trim()]
                                                .filter(Boolean)
                                                .join(' · ');
                                            return (
                                                <button
                                                    key={memberKey(m)}
                                                    type="button"
                                                    onClick={() => !isSelected && onAdd(m)}
                                                    disabled={isSelected}
                                                    className={cn(
                                                        'w-full flex items-center justify-between gap-2 rounded-lg border border-border/50 bg-background px-2.5 py-2 text-left transition-colors',
                                                        isSelected ? 'opacity-60 cursor-not-allowed' : 'hover:bg-muted'
                                                    )}
                                                >
                                                    <span className="flex items-center gap-2 min-w-0">
                                                        <Avatar size={16} />
                                                        <span className="min-w-0 flex flex-col">
                                                            <span className="text-sm font-medium truncate">{m.name}</span>
                                                            {suffix && <span className="text-[10px] text-muted-foreground truncate">{suffix}</span>}
                                                        </span>
                                                    </span>

                                                    <span className="shrink-0 text-muted-foreground">
                                                        {isSelected ? (
                                                            <Check className="size-4 text-primary" />
                                                        ) : (
                                                            <Plus className="size-4" />
                                                        )}
                                                    </span>
                                                </button>
                                            );
                                        })}
                                    </div>
                                </AccordionContent>
                            </AccordionItem>
                        );
                    })}
                </Accordion>
            </div>
        </div>
    );
}

function SortSection({
    members,
    onReorder,
    onRemove,
    onWeightChange,
    removingIds,
    showWeight,
    onClear,
}: {
    members: SelectedMember[];
    onReorder: (members: SelectedMember[]) => void;
    onRemove: (id: string) => void;
    onWeightChange: (id: string, weight: number) => void;
    removingIds: Set<string>;
    showWeight: boolean;
    onClear: () => void;
}) {
    const t = useTranslations('group');

    return (
        <div className="rounded-xl border border-border/50 bg-muted/30 flex flex-col min-h-[70dvh] md:min-h-0">
            <div className="flex items-center justify-between px-3 py-2 border-b border-border/30 bg-muted/50">
                <span className="text-sm font-medium text-foreground">
                    {t('form.items')}
                    {members.length > 0 && (
                        <span className="ml-1.5 text-xs text-muted-foreground font-normal">
                            ({members.length})
                        </span>
                    )}
                </span>
                <button
                    type="button"
                    onClick={onClear}
                    disabled={members.length === 0}
                    className={cn(
                        'flex items-center gap-1 px-2 py-1 rounded-lg text-xs font-medium transition-colors',
                        members.length === 0
                            ? 'text-muted-foreground/50 cursor-not-allowed'
                            : 'hover:bg-muted text-muted-foreground hover:text-foreground'
                    )}
                    title={t('form.clear')}
                >
                    <Trash2 className="size-3.5" />
                    <span>{t('form.clear')}</span>
                </button>
            </div>

            <div className="flex-1 min-h-0">
                <MemberList
                    members={members}
                    onReorder={onReorder}
                    onRemove={onRemove}
                    onWeightChange={onWeightChange}
                    removingIds={removingIds}
                    showWeight={showWeight}
                    showConfirmDelete={false}
                />
            </div>
        </div>
    );
}

export function GroupEditor({
    initial,
    submitText,
    submittingText,
    isSubmitting,
    onSubmit,
    onCancel,
    nameLabel,
}: {
    initial?: Partial<GroupEditorValues>;
    submitText: string;
    submittingText: string;
    isSubmitting: boolean;
    onSubmit: (values: GroupEditorValues) => void;
    onCancel?: () => void;
    nameLabel?: string;
}) {
    const t = useTranslations('group');
    const { data: modelChannels = [] } = useModelChannelList();

    const [groupName, setGroupName] = useState(initial?.name ?? '');
    const [matchRegex, setMatchRegex] = useState(initial?.match_regex ?? '');
    const [mode, setMode] = useState<GroupMode>((initial?.mode ?? 1) as GroupMode);
    const [firstTokenTimeOut, setFirstTokenTimeOut] = useState<number>(initial?.first_token_time_out ?? 0);
    const [sessionKeepTime, setSessionKeepTime] = useState<number>(initial?.session_keep_time ?? 0);
    const [retryEnabled, setRetryEnabled] = useState<boolean>(initial?.retry_enabled ?? false);
    const [maxRetries, setMaxRetries] = useState<number>(initial?.max_retries ?? 3);
    const [systemPromptMode, setSystemPromptMode] = useState<SystemPromptMode>(initial?.system_prompt_mode ?? SystemPromptMode.Off);
    const [systemPrompt, setSystemPrompt] = useState<string>(initial?.system_prompt ?? '');
    const [systemPromptSanitizeFingerprints, setSystemPromptSanitizeFingerprints] = useState<boolean>(initial?.system_prompt_sanitize_fingerprints ?? false);
    const [systemPromptFingerprintRules, setSystemPromptFingerprintRules] = useState<string>(initial?.system_prompt_fingerprint_rules ?? '');
    const [conversationRuleState, setConversationRuleState] = useState<ParsedConversationRules>(() => parseConversationRules(initial?.conversation_rewrite_rules ?? ''));
    const nextConversationRuleId = useRef(0);
    const [selectedMembers, setSelectedMembers] = useState<SelectedMember[]>(initial?.members ?? []);
    const [removingIds, setRemovingIds] = useState<Set<string>>(new Set());

    const groupKey = normalizeKey(groupName);
    const regexKey = matchRegex.trim();

    const { matchedModelChannels, regexError } = useMemo(() => {
        const parseRegex = (input: string): RegExp => {
            const inlineMatch = input.match(/^\(\?([ism]+)\)(.+)$/);
            if (inlineMatch) {
                const flagMap: Record<string, string> = { i: 'i', s: 's', m: 'm' };
                const flags = inlineMatch[1].split('').map(f => flagMap[f] || '').join('');
                return new RegExp(inlineMatch[2], flags);
            }

            return new RegExp(input);
        };

        if (regexKey) {
            try {
                const re = parseRegex(regexKey);
                return { matchedModelChannels: modelChannels.filter((mc) => re.test(mc.name)), regexError: '' };
            } catch (e) {
                return { matchedModelChannels: [], regexError: (e as Error)?.message ?? 'Invalid regex' };
            }
        }
        if (!groupKey) return { matchedModelChannels: [], regexError: '' };
        return { matchedModelChannels: modelChannels.filter((mc) => matchesGroupName(mc.name, groupKey)), regexError: '' };
    }, [groupKey, regexKey, modelChannels]);

    const handleAddMember = useCallback((channel: LLMChannel) => {
        const key = memberKey(channel);
        setSelectedMembers((prev) => {
            if (prev.some((m) => m.id === key)) return prev;
            return [...prev, { ...channel, id: key, weight: 1 }];
        });
    }, []);

    const autoAddDisabled = useMemo(() => {
        if ((!regexKey && !groupKey) || regexError || matchedModelChannels.length === 0) return true;
        const existing = new Set(selectedMembers.map((m) => m.id));
        return matchedModelChannels.every((mc) => existing.has(memberKey(mc)));
    }, [groupKey, regexKey, regexError, matchedModelChannels, selectedMembers]);

    const handleAutoAdd = useCallback(() => {
        if (matchedModelChannels.length === 0) return;
        setSelectedMembers((prev) => {
            const existing = new Set(prev.map((m) => m.id));
            const toAdd = matchedModelChannels
                .filter((mc) => !existing.has(memberKey(mc)))
                .map((mc) => ({ ...mc, id: memberKey(mc), weight: 1 }));
            return toAdd.length ? [...prev, ...toAdd] : prev;
        });
    }, [matchedModelChannels]);

    const handleWeightChange = useCallback((id: string, weight: number) => {
        setSelectedMembers((prev) => prev.map((m) => m.id === id ? { ...m, weight } : m));
    }, []);

    const handleRemoveMember = useCallback((id: string) => {
        setRemovingIds((prev) => new Set(prev).add(id));
        setTimeout(() => {
            setSelectedMembers((prev) => prev.filter((m) => m.id !== id));
            setRemovingIds((prev) => { const n = new Set(prev); n.delete(id); return n; });
        }, 200);
    }, []);

    const handleClearMembers = useCallback(() => {
        setSelectedMembers([]);
        setRemovingIds(new Set());
    }, []);

    const systemPromptBytes = new TextEncoder().encode(systemPrompt).length;
    const systemPromptValid = systemPromptMode === SystemPromptMode.Off || (systemPrompt.trim().length > 0 && systemPromptBytes <= 64000);
    const fingerprintRuleLines = systemPromptFingerprintRules.split('\n').map((line) => line.trim()).filter(Boolean);
    const fingerprintRulesBytes = new TextEncoder().encode(systemPromptFingerprintRules).length;
    const fingerprintRulesValid = fingerprintRulesBytes <= 64000 && fingerprintRuleLines.length <= 256 && fingerprintRuleLines.every((line) => {
        let ruleText = line;
        if (line.startsWith('[')) {
            const end = line.indexOf(']');
            if (end <= 1 || line.slice(1, end).trim() !== 'system') return false;
            ruleText = line.slice(end + 1).trim();
        }
        return ruleText.split('=>', 1)[0].trim().length > 0;
    });
    const serializedConversationRules = useMemo(
        () => serializeConversationRules(conversationRuleState),
        [conversationRuleState]
    );
    const conversationRulesBytes = new TextEncoder().encode(serializedConversationRules).length;
    const conversationRuleCount = conversationRuleState.rules.length + conversationRuleState.unrecognized.length;
    const conversationRulesComplete = conversationRuleState.rules.every(
        (rule) => rule.scopes.length > 0 && rule.match.trim().length > 0
    );
    const conversationRulesWithinLimits = conversationRuleCount <= MAX_CONVERSATION_RULES
        && conversationRulesBytes <= MAX_CONVERSATION_RULE_BYTES;
    const conversationRulesValid = conversationRulesComplete && conversationRulesWithinLimits;
    const updateConversationRule = (id: string, update: Partial<ConversationRewriteRule>) => {
        setConversationRuleState((current) => ({
            ...current,
            rules: current.rules.map((rule) => rule.id === id ? { ...rule, ...update } : rule),
        }));
    };
    const addConversationRule = () => {
        const id = `new-${nextConversationRuleId.current++}`;
        setConversationRuleState((current) => ({
            ...current,
            rules: [...current.rules, { id, scopes: ['user'], match: '', replacement: '' }],
        }));
    };
    const removeConversationRule = (id: string) => {
        setConversationRuleState((current) => ({
            ...current,
            rules: current.rules.filter((rule) => rule.id !== id),
        }));
    };
    const removeUnrecognizedRule = (id: string) => {
        setConversationRuleState((current) => ({
            ...current,
            unrecognized: current.unrecognized.filter((line) => line.id !== id),
        }));
    };
    const isValid = groupKey.length > 0 && selectedMembers.length > 0 && !regexError && systemPromptValid && (!systemPromptSanitizeFingerprints || fingerprintRulesValid) && conversationRulesValid;

    const handleSubmit = (event: FormEvent<HTMLFormElement>) => {
        event.preventDefault();
        if (!isValid) return;
        onSubmit({
            name: groupName,
            match_regex: regexKey,
            mode,
            first_token_time_out: firstTokenTimeOut,
            session_keep_time: sessionKeepTime,
            retry_enabled: retryEnabled,
            max_retries: maxRetries,
            system_prompt_mode: systemPromptMode,
            system_prompt: systemPrompt,
            system_prompt_sanitize_fingerprints: systemPromptSanitizeFingerprints,
            system_prompt_fingerprint_rules: systemPromptFingerprintRules,
            conversation_rewrite_rules: serializedConversationRules,
            members: selectedMembers,
        });
    };


    return (
        <form onSubmit={handleSubmit} className="flex flex-col h-full min-h-0">
            <div className="flex-1 min-h-0 overflow-y-auto px-1">
                <FieldGroup className="gap-4 flex flex-col min-h-full">
                    <div className="grid grid-cols-1 md:grid-cols-2 lg:grid-cols-4 gap-4">
                        <Field>
                            <FieldLabel htmlFor="group-name">{nameLabel ?? t('form.name')}</FieldLabel>
                            <Input
                                id="group-name"
                                value={groupName}
                                onChange={(e) => setGroupName(e.target.value)}
                                className="rounded-xl"
                            />
                        </Field>
                        <Field>
                            <FieldLabel htmlFor="group-match-regex">{t('form.matchRegex')}</FieldLabel>
                            <Input
                                id="group-match-regex"
                                value={matchRegex}
                                onChange={(e) => setMatchRegex(e.target.value)}
                                className="rounded-xl"
                                placeholder={t('form.matchRegexPlaceholder')}
                            />
                            {regexError && (
                                <p className="mt-1 text-xs text-destructive">
                                    {t('form.matchRegexInvalid')}: {regexError}
                                </p>
                            )}
                        </Field>

                        <Field>
                            <FieldLabel htmlFor="group-first-token-time-out">
                                {t('form.firstTokenTimeOut')}
                                <TooltipProvider>
                                    <Tooltip>
                                        <TooltipTrigger asChild>
                                            <HelpCircle className="size-4 text-muted-foreground cursor-help" />
                                        </TooltipTrigger>
                                        <TooltipContent>
                                            {t('form.firstTokenTimeOutHint')}
                                        </TooltipContent>
                                    </Tooltip>
                                </TooltipProvider>
                            </FieldLabel>
                            <Input
                                id="group-first-token-time-out"
                                type="number"
                                inputMode="numeric"
                                min={0}
                                step={1}
                                value={String(firstTokenTimeOut)}
                                onChange={(e) => {
                                    const raw = e.target.value;
                                    if (raw.trim() === '') {
                                        setFirstTokenTimeOut(0);
                                        return;
                                    }
                                    const n = Number.parseInt(raw, 10);
                                    setFirstTokenTimeOut(Number.isFinite(n) && n > 0 ? n : 0);
                                }}
                                className="rounded-xl"
                            />
                        </Field>

                        <Field>
                            <FieldLabel htmlFor="group-session-keep-time">
                                {t('form.sessionKeepTime')}
                                <TooltipProvider>
                                    <Tooltip>
                                        <TooltipTrigger asChild>
                                            <HelpCircle className="size-4 text-muted-foreground cursor-help" />
                                        </TooltipTrigger>
                                        <TooltipContent>
                                            {t('form.sessionKeepTimeHint')}
                                        </TooltipContent>
                                    </Tooltip>
                                </TooltipProvider>
                            </FieldLabel>
                            <Input
                                id="group-session-keep-time"
                                type="number"
                                inputMode="numeric"
                                min={0}
                                step={1}
                                value={String(sessionKeepTime)}
                                onChange={(e) => {
                                    const raw = e.target.value;
                                    if (raw.trim() === '') {
                                        setSessionKeepTime(0);
                                        return;
                                    }
                                    const n = Number.parseInt(raw, 10);
                                    setSessionKeepTime(Number.isFinite(n) && n > 0 ? n : 0);
                                }}
                                className="rounded-xl"
                            />
                        </Field>
                    </div>

                    {/* Mode + Retry Toggle */}
                    <div className="flex flex-col gap-2 sm:flex-row sm:items-center">
                        <div className="flex gap-1 flex-1">
                            {([1, 2, 3, 4] as const).map((m) => (
                                <button
                                    key={m}
                                    type="button"
                                    onClick={() => setMode(m)}
                                    className={cn(
                                        'flex-1 py-1 text-xs rounded-lg transition-colors',
                                        mode === m ? 'bg-primary text-primary-foreground' : 'bg-muted hover:bg-muted/80'
                                    )}
                                >
                                    {t(`mode.${MODE_LABELS[m]}`)}
                                </button>
                            ))}
                        </div>
                        <TooltipProvider>
                            <Tooltip>
                                <TooltipTrigger asChild>
                                    <label className="flex items-center gap-1.5 shrink-0 cursor-pointer">
                                        <Switch
                                            checked={retryEnabled}
                                            onCheckedChange={setRetryEnabled}
                                        />
                                        <span className="text-xs text-muted-foreground">{t('form.retryEnabled')}</span>
                                    </label>
                                </TooltipTrigger>
                                <TooltipContent>
                                    {t('form.retryEnabledHint')}
                                </TooltipContent>
                            </Tooltip>
                        </TooltipProvider>
                        {retryEnabled && (
                            <TooltipProvider>
                                <Tooltip>
                                    <TooltipTrigger asChild>
                                        <label className="flex items-center gap-1.5 shrink-0">
                                            <Input
                                                type="number"
                                                inputMode="numeric"
                                                min={1}
                                                step={1}
                                                value={String(maxRetries)}
                                                onChange={(e) => {
                                                    const raw = e.target.value;
                                                    if (raw.trim() === '') { setMaxRetries(1); return; }
                                                    const n = Number.parseInt(raw, 10);
                                                    setMaxRetries(Number.isFinite(n) && n > 0 ? n : 1);
                                                }}
                                                className="w-16 h-7 rounded-lg text-xs text-center"
                                            />
                                            <span className="text-xs text-muted-foreground">{t('form.maxRetries')}</span>
                                        </label>
                                    </TooltipTrigger>
                                    <TooltipContent>
                                        {t('form.maxRetriesHint')}
                                    </TooltipContent>
                                </Tooltip>
                            </TooltipProvider>
                        )}
                    </div>

                    <div className="grid grid-cols-1 gap-4 border-t border-border/40 pt-4 xl:grid-cols-2">
                        <section className="min-w-0 rounded-xl border border-border/60 bg-card p-4 shadow-xs" aria-labelledby="system-prompt-heading">
                            <div className="mb-4">
                                <h3 id="system-prompt-heading" className="text-sm font-semibold text-foreground">
                                    {t('form.systemPromptManagement')}
                                </h3>
                                <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
                                    {t('form.systemPromptManagementDescription')}
                                </p>
                            </div>

                            <div className="grid gap-4 sm:grid-cols-[11rem_minmax(0,1fr)]">
                                <Field>
                                    <FieldLabel>{t('form.systemPromptMode')}</FieldLabel>
                                    <div className="grid grid-cols-2 gap-1">
                                        {Object.values(SystemPromptMode).map((value) => (
                                            <button
                                                key={value}
                                                type="button"
                                                onClick={() => setSystemPromptMode(value)}
                                                aria-pressed={systemPromptMode === value}
                                                className={cn(
                                                    'min-h-9 rounded-lg px-2 py-1 text-xs font-medium outline-none transition-colors focus-visible:ring-3 focus-visible:ring-ring/50',
                                                    systemPromptMode === value ? 'bg-primary text-primary-foreground' : 'bg-muted text-muted-foreground hover:bg-muted/80 hover:text-foreground'
                                                )}
                                            >
                                                {t(`form.systemPromptModes.${value}`)}
                                            </button>
                                        ))}
                                    </div>
                                    {systemPromptMode === SystemPromptMode.Override && (
                                        <p className="flex items-start gap-1.5 rounded-lg bg-destructive/10 p-2 text-xs leading-relaxed text-destructive">
                                            <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                                            <span>{t('form.systemPromptOverrideWarning')}</span>
                                        </p>
                                    )}
                                </Field>

                                <Field>
                                    <div className="flex items-center justify-between gap-2">
                                        <FieldLabel htmlFor="group-system-prompt">{t('form.systemPrompt')}</FieldLabel>
                                        <span className="shrink-0 text-[11px] text-muted-foreground">{systemPromptBytes}/64000 B</span>
                                    </div>
                                    <textarea
                                        id="group-system-prompt"
                                        value={systemPrompt}
                                        onChange={(event) => setSystemPrompt(event.target.value)}
                                        disabled={systemPromptMode === SystemPromptMode.Off}
                                        placeholder={t('form.systemPromptPlaceholder')}
                                        className="min-h-24 w-full resize-y rounded-lg border border-input bg-transparent px-3 py-2 text-sm outline-none transition-[color,box-shadow,border-color] placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50 disabled:cursor-not-allowed disabled:bg-muted/50 disabled:opacity-60"
                                    />
                                    {!systemPromptValid && (
                                        <p className="text-xs text-destructive">{t('form.systemPromptRequired')}</p>
                                    )}
                                </Field>
                            </div>

                            <div className="mt-4 border-t border-border/50 pt-3">
                                <label className="flex cursor-pointer items-center gap-2 text-xs text-muted-foreground">
                                    <Checkbox
                                        checked={systemPromptSanitizeFingerprints}
                                        onCheckedChange={setSystemPromptSanitizeFingerprints}
                                    />
                                    {t('form.systemPromptSanitizeFingerprints')}
                                </label>
                                {systemPromptSanitizeFingerprints ? (
                                    <details className="group/fingerprint mt-3">
                                        <summary className="flex min-h-9 cursor-pointer list-none items-center gap-2 rounded-lg bg-muted px-3 py-2 text-xs font-medium outline-none transition-colors hover:bg-muted/80 focus-visible:ring-3 focus-visible:ring-ring/50 [&::-webkit-details-marker]:hidden">
                                            <span className="min-w-0 flex-1 truncate">{t('form.systemPromptFingerprintRules')}</span>
                                            <span className="shrink-0 font-normal text-muted-foreground">{fingerprintRuleLines.length}/256 · {fingerprintRulesBytes}/64000 B</span>
                                            <ChevronDownIcon className="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-open/fingerprint:rotate-180 motion-reduce:transition-none" />
                                        </summary>
                                        <textarea
                                            id="group-system-prompt-fingerprint-rules"
                                            aria-label={t('form.systemPromptFingerprintRules')}
                                            value={systemPromptFingerprintRules}
                                            onChange={(event) => setSystemPromptFingerprintRules(event.target.value)}
                                            placeholder={t('form.systemPromptFingerprintRulesPlaceholder')}
                                            className="mt-2 min-h-20 w-full resize-y rounded-lg border border-input bg-transparent px-3 py-2 font-mono text-xs outline-none transition-[color,box-shadow,border-color] placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-3 focus-visible:ring-ring/50"
                                        />
                                    </details>
                                ) : null}
                                {systemPromptSanitizeFingerprints && !fingerprintRulesValid ? (
                                    <p className="mt-2 text-xs text-destructive">{t('form.systemPromptFingerprintRulesInvalid')}</p>
                                ) : null}
                            </div>
                        </section>

                        <section className="min-w-0 rounded-xl border border-border/60 bg-card p-4 shadow-xs" aria-labelledby="conversation-rules-heading">
                            <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
                                <div className="min-w-0">
                                    <h3 id="conversation-rules-heading" className="text-sm font-semibold text-foreground">
                                        {t('form.conversationRewriteRules')}
                                    </h3>
                                    <p className="mt-1 text-xs leading-relaxed text-muted-foreground">
                                        {t('form.conversationRewriteRulesDescription')}
                                    </p>
                                </div>
                                <span className={cn(
                                    'shrink-0 rounded-full bg-muted px-2.5 py-1 text-xs font-medium text-muted-foreground',
                                    !conversationRulesWithinLimits && 'bg-destructive/10 text-destructive'
                                )}>
                                    {t('form.conversationRewriteRuleCount', { count: conversationRuleCount })}
                                </span>
                            </div>

                            <div className="mt-4 max-h-96 space-y-3 overflow-y-auto pr-1">
                                {conversationRuleState.rules.length === 0 ? (
                                    <div className="rounded-lg border border-dashed border-border bg-muted/30 px-4 py-6 text-center text-xs text-muted-foreground">
                                        {t('form.conversationRewriteRulesEmpty')}
                                    </div>
                                ) : conversationRuleState.rules.map((rule, index) => {
                                    const matchInvalid = rule.match.trim().length === 0;
                                    const scopeInvalid = rule.scopes.length === 0;
                                    return (
                                        <div
                                            key={rule.id}
                                            className="animate-in fade-in slide-in-from-top-1 rounded-lg border border-border/60 bg-muted/20 p-3 duration-200 ease-[cubic-bezier(0.16,1,0.3,1)] motion-reduce:animate-none"
                                            style={{ animationDelay: `${Math.min(index, 6) * 25}ms` }}
                                        >
                                            <div className="grid grid-cols-1 gap-3 sm:grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] sm:items-end">
                                                <Field>
                                                    <FieldLabel htmlFor={`${rule.id}-match`}>{t('form.conversationRewriteMatch')}</FieldLabel>
                                                    <Input
                                                        id={`${rule.id}-match`}
                                                        value={rule.match}
                                                        onChange={(event) => updateConversationRule(rule.id, { match: event.target.value })}
                                                        placeholder={t('form.conversationRewriteMatchPlaceholder')}
                                                        aria-invalid={matchInvalid}
                                                        className="rounded-lg"
                                                    />
                                                </Field>
                                                <Field>
                                                    <FieldLabel htmlFor={`${rule.id}-replacement`}>{t('form.conversationRewriteReplacement')}</FieldLabel>
                                                    <Input
                                                        id={`${rule.id}-replacement`}
                                                        value={rule.replacement}
                                                        onChange={(event) => updateConversationRule(rule.id, { replacement: event.target.value })}
                                                        placeholder={t('form.conversationRewriteReplacementPlaceholder')}
                                                        className="rounded-lg"
                                                    />
                                                </Field>
                                                <Button
                                                    type="button"
                                                    variant="ghost"
                                                    size="icon"
                                                    onClick={() => removeConversationRule(rule.id)}
                                                    aria-label={t('form.conversationRewriteRemove')}
                                                    title={t('form.conversationRewriteRemove')}
                                                    className="text-muted-foreground hover:text-destructive"
                                                >
                                                    <Trash2 className="size-4" />
                                                </Button>
                                            </div>

                                            <fieldset className="mt-3">
                                                <legend className="text-xs font-medium text-foreground">{t('form.conversationRewriteScopes')}</legend>
                                                <div className="mt-2 grid grid-cols-1 gap-2 sm:grid-cols-3">
                                                    {CONVERSATION_SCOPE_ORDER.map((scope) => {
                                                        const checked = rule.scopes.includes(scope);
                                                        return (
                                                            <label
                                                                key={scope}
                                                                className={cn(
                                                                    'flex cursor-pointer items-start gap-2 rounded-lg border px-2.5 py-2 transition-colors',
                                                                    checked ? 'border-primary/40 bg-primary/5' : 'border-border/60 bg-background hover:bg-muted/50'
                                                                )}
                                                            >
                                                                <Checkbox
                                                                    checked={checked}
                                                                    onCheckedChange={(nextChecked) => updateConversationRule(rule.id, {
                                                                        scopes: nextChecked
                                                                            ? CONVERSATION_SCOPE_ORDER.filter((value) => value === scope || rule.scopes.includes(value))
                                                                            : rule.scopes.filter((value) => value !== scope),
                                                                    })}
                                                                    aria-invalid={scopeInvalid}
                                                                    className="mt-0.5"
                                                                />
                                                                <span className="min-w-0">
                                                                    <span className="block text-xs font-medium text-foreground">{t(`form.conversationRewriteScope.${scope}`)}</span>
                                                                    <span className="mt-0.5 block text-[11px] leading-snug text-muted-foreground">{t(`form.conversationRewriteScopeDescription.${scope}`)}</span>
                                                                </span>
                                                            </label>
                                                        );
                                                    })}
                                                </div>
                                            </fieldset>

                                            {(matchInvalid || scopeInvalid) && (
                                                <p className="mt-2 text-xs text-destructive">{t('form.conversationRewriteRuleIncomplete')}</p>
                                            )}
                                        </div>
                                    );
                                })}
                            </div>

                            <Button
                                type="button"
                                variant="outline"
                                size="sm"
                                onClick={addConversationRule}
                                disabled={conversationRuleCount >= MAX_CONVERSATION_RULES}
                                className="mt-3 w-full rounded-lg border-dashed"
                            >
                                <Plus className="size-4" />
                                {t('form.conversationRewriteAdd')}
                            </Button>

                            {conversationRuleState.unrecognized.length > 0 && (
                                <div className="mt-4 rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-amber-900 dark:text-amber-200">
                                    <div className="flex items-start gap-2">
                                        <AlertTriangle className="mt-0.5 size-4 shrink-0" />
                                        <div className="min-w-0">
                                            <p className="text-xs font-semibold">{t('form.conversationRewriteLegacyTitle')}</p>
                                            <p className="mt-0.5 text-[11px] leading-relaxed opacity-80">{t('form.conversationRewriteLegacyDescription')}</p>
                                        </div>
                                    </div>
                                    <ul className="mt-2 space-y-1.5">
                                        {conversationRuleState.unrecognized.map((line) => (
                                            <li key={line.id} className="flex min-w-0 items-center gap-2 rounded-md bg-background/70 px-2 py-1.5">
                                                <code className="min-w-0 flex-1 whitespace-pre-wrap break-all text-[11px] text-foreground">{line.value}</code>
                                                <Button
                                                    type="button"
                                                    variant="ghost"
                                                    size="icon-sm"
                                                    onClick={() => removeUnrecognizedRule(line.id)}
                                                    aria-label={t('form.conversationRewriteLegacyRemove')}
                                                    title={t('form.conversationRewriteLegacyRemove')}
                                                    className="text-muted-foreground hover:text-destructive"
                                                >
                                                    <Trash2 className="size-3.5" />
                                                </Button>
                                            </li>
                                        ))}
                                    </ul>
                                </div>
                            )}

                            {!conversationRulesWithinLimits ? (
                                <p className="mt-3 flex items-start gap-1.5 text-xs text-destructive">
                                    <AlertTriangle className="mt-0.5 size-3.5 shrink-0" />
                                    {t('form.conversationRewriteRulesLimitError')}
                                </p>
                            ) : null}
                        </section>
                    </div>

                    <div className="min-h-[32rem] md:flex-1 md:min-h-[32rem]">
                        <div className="grid grid-cols-1 gap-4 md:h-full md:min-h-0 md:grid-cols-2">
                            <ModelPickerSection
                                modelChannels={modelChannels}
                                selectedMembers={selectedMembers}
                                onAdd={handleAddMember}
                                onAutoAdd={handleAutoAdd}
                                autoAddDisabled={autoAddDisabled}
                            />
                            <SortSection
                                members={selectedMembers}
                                onReorder={setSelectedMembers}
                                onRemove={handleRemoveMember}
                                onWeightChange={handleWeightChange}
                                removingIds={removingIds}
                                showWeight={mode === 4}
                                onClear={handleClearMembers}
                            />
                        </div>
                    </div>
                </FieldGroup>
            </div>

            <div className="mt-auto shrink-0 px-1 pt-4">
                <div className="flex gap-2">
                    {onCancel && (
                        <Button type="button" variant="secondary" className="flex-1 rounded-xl h-11" onClick={onCancel}>
                            {t('detail.actions.cancel')}
                        </Button>
                    )}
                    <Button
                        type="submit"
                        disabled={!isValid || isSubmitting}
                        className="flex-1 rounded-xl h-11"
                    >
                        {isSubmitting ? submittingText : submitText}
                    </Button>
                </div>
            </div>
        </form>
    );
}
