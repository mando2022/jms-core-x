import { Button, Modal } from "./ui";

type Props = {
  open: boolean;
  title: string;
  message?: string;
  details?: { label: string; value: string }[];
  confirmText?: string;
  cancelText?: string;
  danger?: boolean;
  onConfirm: () => void;
  onCancel: () => void;
};

export function ConfirmDialog({
  open,
  title,
  message,
  details = [],
  confirmText = "Confirm",
  cancelText = "Cancel",
  danger = false,
  onConfirm,
  onCancel,
}: Props) {
  return (
    <Modal
      open={open}
      title={title}
      onClose={onCancel}
      size="sm"
      footer={(
        <>
          <Button variant="secondary" onClick={onCancel}>{cancelText}</Button>
          <Button variant={danger ? "danger" : "primary"} onClick={onConfirm}>{confirmText}</Button>
        </>
      )}
    >
      {message && <div className="cxUiConfirmMessage">{message}</div>}
      {details.length > 0 && (
        <div className="cxUiConfirmDetails">
          {details.map((detail, index) => (
            <div className="cxUiConfirmDetail" key={`${detail.label}:${index}`}>
              <div className="cxUiConfirmDetailLabel">{detail.label}</div>
              <div className="cxUiConfirmDetailValue">{detail.value}</div>
            </div>
          ))}
        </div>
      )}
    </Modal>
  );
}
