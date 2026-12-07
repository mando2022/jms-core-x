import { product } from "../product/identity";

export default function FooterDock() {
	return (
		<div
			style={{
				position: "fixed",
				left: 0,
				right: 0,
				bottom: 10,
				display: "flex",
				justifyContent: "space-between",
				padding: "0 14px",
				pointerEvents: "none",
				zIndex: 20,
			}}
		>
			<div
				style={{
					fontSize: 11,
					letterSpacing: 0.4,
					color: "rgba(230,234,240,0.48)",
					textShadow: "0 1px 0 rgba(0,0,0,0.35)",
					userSelect: "none",
				}}
			>
				{product.company}
			</div>
			<div
				style={{
					fontSize: 11,
					letterSpacing: 0.4,
					color: "rgba(230,234,240,0.48)",
					textShadow: "0 1px 0 rgba(0,0,0,0.35)",
					userSelect: "none",
				}}
			>
				{product.name} · {product.version}
			</div>
		</div>
	);
}
