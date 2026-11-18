package main

import (
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"image"
	"math"

	"github.com/gogpu/gputypes"
	"github.com/gogpu/wgpu"
	"nimbleterminal.dev/ntgpuimage"
)

//go:embed grade.wgsl
var shader string

type controls struct {
	exposure, contrast, saturation float64
	mirror                         bool
	blurRadius, swirlDegrees       float64
	centerX, centerY               float64 // percentages across and down the output image
}

var neutral = controls{contrast: 1, saturation: 1, centerX: 50, centerY: 50}

// Three aligned 16-byte blocks, matching Adjustments in grade.wgsl.
const uniformBytes = 48

type filter struct {
	r        *ntgpuimage.Renderer
	texture  *ntgpuimage.Texture
	uniform  *wgpu.Buffer
	group    *wgpu.BindGroup
	pipeline *wgpu.RenderPipeline
}

func newFilter(ctx context.Context, bounds image.Rectangle) (*filter, error) {
	r, err := ntgpuimage.New(ctx, ntgpuimage.Options{Width: bounds.Dx(), Height: bounds.Dy(), Label: "Camera Lab"})
	if err != nil {
		return nil, err
	}
	// GoGPU's native fallback can blit a texture but does not execute this WGSL grade.
	if info := r.AdapterInfo(); info.Backend == gputypes.BackendEmpty && info.DeviceType == gputypes.DeviceTypeCPU {
		r.Close()
		return nil, errors.New("Camera Lab requires a shader-capable WebGPU adapter")
	}
	f := &filter{r: r}
	f.texture, err = r.NewTexture(bounds.Dx(), bounds.Dy(), ntgpuimage.TextureOptions{})
	if err == nil {
		err = r.Do(f.setup)
	}
	if err != nil {
		f.close()
		return nil, err
	}
	return f, nil
}

func (f *filter) setup(d *wgpu.Device) (err error) {
	module, err := d.CreateShaderModule(&wgpu.ShaderModuleDescriptor{WGSL: shader})
	if err != nil {
		return err
	}
	defer module.Release()
	params, err := d.CreateBindGroupLayout(&wgpu.BindGroupLayoutDescriptor{Entries: []gputypes.BindGroupLayoutEntry{{
		Binding: 0, Visibility: gputypes.ShaderStageFragment, Buffer: &gputypes.BufferBindingLayout{Type: gputypes.BufferBindingTypeUniform, MinBindingSize: uniformBytes},
	}}})
	if err != nil {
		return err
	}
	defer params.Release()
	f.uniform, err = d.CreateBuffer(&wgpu.BufferDescriptor{Size: uniformBytes, Usage: gputypes.BufferUsageUniform | gputypes.BufferUsageCopyDst})
	if err != nil {
		return err
	}
	f.group, err = d.CreateBindGroup(&wgpu.BindGroupDescriptor{Layout: params, Entries: []wgpu.BindGroupEntry{{Binding: 0, Buffer: f.uniform, Size: uniformBytes}}})
	if err != nil {
		return err
	}
	layout, err := d.CreatePipelineLayout(&wgpu.PipelineLayoutDescriptor{BindGroupLayouts: []*wgpu.BindGroupLayout{f.texture.BindGroupLayout(), params}})
	if err != nil {
		return err
	}
	defer layout.Release()
	f.pipeline, err = d.CreateRenderPipeline(&wgpu.RenderPipelineDescriptor{
		Layout: layout, Vertex: wgpu.VertexState{Module: module, EntryPoint: "vs_main"},
		Fragment:  &wgpu.FragmentState{Module: module, EntryPoint: "fs_main", Targets: []gputypes.ColorTargetState{{Format: gputypes.TextureFormatRGBA8Unorm, WriteMask: gputypes.ColorWriteMaskAll}}},
		Primitive: gputypes.PrimitiveState{Topology: gputypes.PrimitiveTopologyTriangleList, CullMode: gputypes.CullModeNone}, Multisample: gputypes.DefaultMultisampleState(),
	})
	return err
}

func (f *filter) apply(ctx context.Context, src *image.RGBA, c controls) (*image.NRGBA, error) {
	if err := f.texture.Update(src); err != nil {
		return nil, err
	}
	packed := [uniformBytes / 4]float32{
		float32(c.exposure), float32(c.contrast), float32(c.saturation), 0,
		float32(c.blurRadius), float32(c.swirlDegrees * math.Pi / 180),
		1 / float32(src.Rect.Dx()), 1 / float32(src.Rect.Dy()),
		float32(c.centerX / 100), float32(c.centerY / 100),
	}
	if c.mirror {
		packed[3] = 1
	}
	var params [uniformBytes]byte
	for i, v := range packed {
		binary.LittleEndian.PutUint32(params[i*4:], math.Float32bits(v))
	}
	img, _, err := f.r.Render(ctx, func(frame *ntgpuimage.Frame) error {
		if err := frame.Device.Queue().WriteBuffer(f.uniform, 0, params[:]); err != nil {
			return err
		}
		pass, err := frame.Encoder.BeginRenderPass(&wgpu.RenderPassDescriptor{ColorAttachments: []wgpu.RenderPassColorAttachment{{View: frame.Color, LoadOp: gputypes.LoadOpClear, StoreOp: gputypes.StoreOpStore}}})
		if err != nil {
			return err
		}
		pass.SetPipeline(f.pipeline)
		pass.SetBindGroup(0, f.texture.BindGroup(), nil)
		pass.SetBindGroup(1, f.group, nil)
		pass.Draw(gputypes.DrawArgs{VertexCount: 3, InstanceCount: 1})
		return pass.End()
	})
	return img, err
}

func (f *filter) close() {
	_ = f.r.Do(func(*wgpu.Device) error {
		if f.pipeline != nil {
			f.pipeline.Release()
		}
		if f.group != nil {
			f.group.Release()
		}
		if f.uniform != nil {
			f.uniform.Release()
		}
		return nil
	})
	f.r.Close() // also releases the input texture
}
