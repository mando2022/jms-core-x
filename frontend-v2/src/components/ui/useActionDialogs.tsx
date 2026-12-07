import { useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { ConfirmDialog } from "../ConfirmDialog";
import { Button } from "./Button";
import { Input } from "./Input";
import { Modal } from "./Modal";

type Dialog = { kind: "confirm" | "input"; message: string; value: string; danger: boolean };

export function useActionDialogs() {
	const { t } = useTranslation();
	const [dialog, setDialog] = useState<Dialog | null>(null);
	const [value, setValue] = useState("");
	const resolver = useRef<((value: boolean | string | null) => void) | null>(null);
	useEffect(() => () => { resolver.current?.(null); resolver.current = null; }, []);

	function finish(result: boolean | string | null) {
		resolver.current?.(result);
		resolver.current = null;
		setDialog(null);
	}

	function ask(next: Dialog): Promise<boolean | string | null> {
		if (resolver.current) return Promise.resolve(null);
		setValue(next.value);
		setDialog(next);
		return new Promise(resolve => { resolver.current = resolve; });
	}

	const confirm = (message: string, danger = false): Promise<boolean> =>
		ask({ kind: "confirm", message, value: "", danger }).then(result => result === true);
	const prompt = (message: string, initial = ""): Promise<string | null> =>
		ask({ kind: "input", message, value: initial, danger: false }).then(result => typeof result === "string" ? result : null);

	const node = <>
		<ConfirmDialog open={dialog?.kind === "confirm"} title={t("d1.confirmTitle")}
			confirmText={t("d1.confirm")} cancelText={t("d1.cancel")}
			message={dialog?.message} danger={!!dialog?.danger} onConfirm={() => finish(true)} onCancel={() => finish(false)} />
		<Modal open={dialog?.kind === "input"} title={dialog?.message || t("d1.enterValue")} onClose={() => finish(null)} size="sm"
			footer={<><Button onClick={() => finish(null)}>{t("d1.cancel")}</Button><Button variant="primary" onClick={() => finish(value)}>{t("d1.continue")}</Button></>}>
			<Input label={dialog?.message} value={value} autoFocus onChange={event => setValue(event.target.value)}
				onKeyDown={event => { if (event.key === "Enter") finish(value); }} />
		</Modal>
	</>;
	return { confirm, prompt, node };
}
